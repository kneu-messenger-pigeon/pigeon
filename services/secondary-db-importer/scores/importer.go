package scores

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"log/slog"
	"sync"
	"time"
)

type ScoresImporter struct {
	log            *slog.Logger
	db             *sql.DB
	writer         events.WriterInterface
	chunkInterval  time.Duration
	writeThreshold int
	workerPoolSize int
	queue          chan ImportTask
	year           int
}

type ImportTask struct {
	startDatetime time.Time
	endDatetime   time.Time
}

// ScoreQuery uses `UNIQUE INDEX UNQ1_T_EV_9 ON T_EV_9 (ID_OBJ, XI_2, XI_4)` to have sequential student-score in result:
// the halves of one student's lesson come in adjacent rows, which executeImportTask folds into one events.ScoreEvent.
const ScoreQuery = `SELECT ID, ID_OBJ AS STUDENT_ID,
	XI_2 AS LESSON_ID, XI_4 as LESSON_PART,
	ID_T_PD_CMS AS DISCIPLINE_ID, XI_5 as SEMESTER, 
	COALESCE(XR_1, 0) AS SCORE, IIF(XS10_4 IS NULL, 0, 1) AS IS_ABSENT,
	REGDATE,
	( case XS10_5
        when 'Так' then case COALESCE(XR_1, XS10_4, 'NULL') when 'NULL' then 1 else 0 end
        else 1 end ) AS IS_DELETED
FROM T_EV_9
WHERE  REGDATE BETWEEN ? AND ? 
  AND ID_T_PD_CMS IS NOT NULL
ORDER BY ID_OBJ, XI_2, XI_4 ASC`

// execute imports the scores of the range, until ctx is done. It returns the error of the first interval that
// fails, or ctx.Err() when ctx stops the import first.
func (importer *ScoresImporter) execute(
	ctx context.Context, startDatetime time.Time, endDatetime time.Time, year int,
) (err error) {
	if err = importer.db.PingContext(ctx); err != nil {
		return
	}

	startedAt := time.Now()

	importer.year = year

	// The first interval that fails cancels importCtx with its error, and the end of ctx cancels it too:
	// the intervals left are not queued, the queries and writes of the intervals being imported are
	// cancelled, and the workers end.
	importCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	importer.queue = make(chan ImportTask)
	workers := importer.runWorkerPool(importCtx, stop)

	importer.prepareImportTaskQueue(importCtx, startDatetime, endDatetime)
	workers.Wait()

	// a failed interval has its record, and the consumer logs what it does with the error
	err = context.Cause(importCtx)
	if ctx.Err() != nil && errors.Is(err, context.Cause(ctx)) {
		// stopped by ctx, not by an interval: the consumer takes ctx.Err() as no failure of the event,
		// and leaves it to import again after the restart
		err = ctx.Err()
	}
	if err == nil {
		importer.log.Info("import finished", "took", time.Since(startedAt).Round(time.Millisecond).String())
	}
	return
}

// prepareImportTaskQueue queues the intervals of the range, from its end back, until ctx is canceled.
func (importer *ScoresImporter) prepareImportTaskQueue(ctx context.Context, startDatetime time.Time, endDatetime time.Time) {
	chunkEndDatetime := endDatetime
	var chunkStartDatetime time.Time

	taskCount := 0
	for ctx.Err() == nil && startDatetime.Before(chunkEndDatetime) {
		chunkStartDatetime = chunkEndDatetime.Add(-importer.chunkInterval + time.Second)
		if startDatetime.After(chunkStartDatetime) || chunkStartDatetime.Sub(startDatetime) < time.Minute*30 {
			chunkStartDatetime = startDatetime
		}

		task := ImportTask{
			startDatetime: chunkStartDatetime,
			endDatetime:   chunkEndDatetime,
		}
		select {
		case importer.queue <- task:
			taskCount++
		case <-ctx.Done():
			// an interval failed, or the import is cancelled: the loop ends
		}
		chunkEndDatetime = chunkStartDatetime.Add(-time.Second)
	}
	importer.log.Debug("intervals queued", "intervals", taskCount)

	close(importer.queue)
}

// runWorkerPool starts the workers, which import the intervals of the queue, with ctx, until it is closed.
// A worker that fails an interval stops the import with its error, and ends; once the import is stopped,
// stop changes nothing.
func (importer *ScoresImporter) runWorkerPool(ctx context.Context, stop context.CancelCauseFunc) *sync.WaitGroup {
	waitGroup := &sync.WaitGroup{}
	worker := func() {
		defer waitGroup.Done()
		for task := range importer.queue {
			if err := importer.executeImportTask(ctx, task); err != nil {
				stop(err)
				return
			}
		}
	}

	waitGroup.Add(importer.workerPoolSize)
	importer.log.Debug("workers started", "workers", importer.workerPoolSize)
	for i := 0; i < importer.workerPoolSize; i++ {
		go worker()
	}
	return waitGroup
}

// executeImportTask imports the scores of an interval; ctx cancels its query and its writes.
func (importer *ScoresImporter) executeImportTask(ctx context.Context, task ImportTask) (err error) {
	var messages []kafka.Message
	var nextErr error
	writeMessages := func(threshold int) bool {
		// A failed write stops the import, which is then retried for the whole range:
		// do not try the writer again with the event that was still folding when the write failed.
		// Nor write once the import is stopped: kafka-go sends the messages of a cancelled write all the same.
		if nextErr == nil && len(messages) != 0 && len(messages) >= threshold {
			if nextErr = ctx.Err(); nextErr == nil {
				nextErr = importer.writer.WriteMessages(ctx, messages...)
			}
			messages = []kafka.Message{}
			if err == nil && nextErr != nil {
				err = nextErr
			}
		}
		return err == nil
	}
	log := importer.log.With("from", task.startDatetime, "to", task.endDatetime)
	// An interval that fails once the import is stopped, by an interval that failed before it or by the end of
	// ctx, is cut, not failed: its error is that of its cancelled query or write, or one the import does not
	// return.
	logFailure := func(err error, attrs ...any) {
		attrs = append(attrs, "error", err)
		if ctx.Err() != nil {
			log.Debug("interval cancelled", attrs...)
		} else {
			log.Warn("interval failed", attrs...)
		}
	}
	rows, err := importer.db.QueryContext(
		ctx, ScoreQuery, task.startDatetime.Format(dateFormat), task.endDatetime.Format(dateFormat),
	)
	if err != nil {
		logFailure(err)
		return
	}
	defer rows.Close()

	log.Debug("importing interval")
	syncedAt := time.Now()
	message := kafka.Message{
		Key: []byte(events.ScoreEventName),
	}
	eventCount := 0
	addMessage := func(event events.ScoreEvent, isFinished bool) {
		if isFinished {
			eventCount++
			message.Value, _ = json.Marshal(event)
			messages = append(messages, message)
		}
	}
	// The folder joins the adjacent rows of each (student, lesson) into one event,
	// and gives it back finished once a row of the next (student, lesson) comes.
	var folder events.ScoreEventFolder
	i := 0
	for rows.Next() && writeMessages(importer.writeThreshold) {
		i++
		var header events.ScoreHeader
		var part events.ScorePart
		err = rows.Scan(
			&part.Id, &header.StudentId,
			&header.LessonId, &part.LessonPart,
			&header.DisciplineId, &header.Semester,
			&part.Value, &part.IsAbsent,
			&part.UpdatedAt, &part.IsDeleted,
		)

		if err == nil {
			header.Year = importer.year
			header.SyncedAt = syncedAt
			header.ScoreSource = events.Secondary
			addMessage(folder.Add(header, part))
		}
	}
	if err == nil && rows.Err() != nil {
		err = rows.Err()
	}

	// The last event has no next row to finish it, so flush it. After a read error it is written too,
	// like the events finished before the error: it holds only rows that were read fine. Unless the import
	// is stopped: then nothing more is written.
	// First write the batch that reached the threshold, so that the last event does not make it bigger.
	writeMessages(importer.writeThreshold)
	addMessage(folder.Flush())
	writeMessages(0)
	took := time.Since(syncedAt).Round(time.Millisecond).String()
	if err != nil {
		logFailure(err, "scores", i, "events", eventCount, "took", took)
	} else {
		log.Debug("interval imported", "scores", i, "events", eventCount, "took", took)
	}

	return
}
