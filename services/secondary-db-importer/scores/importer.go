package scores

import (
	"context"
	"database/sql"
	"encoding/json"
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

func (importer *ScoresImporter) execute(startDatetime time.Time, endDatetime time.Time, year int) (err error) {
	if err = importer.db.Ping(); err != nil {
		return
	}

	startedAt := time.Now()

	importer.year = year

	// The first interval that fails cancels ctx with its error: the intervals left are not queued,
	// and the workers end once the intervals they are importing are done.
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	importer.queue = make(chan ImportTask)
	workers := importer.runWorkerPool(stop)

	importer.prepareImportTaskQueue(ctx, startDatetime, endDatetime)
	workers.Wait()

	// a failed interval has its record, and the consumer logs what it does with the error
	err = context.Cause(ctx)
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
			// an interval failed: the loop ends
		}
		chunkEndDatetime = chunkStartDatetime.Add(-time.Second)
	}
	importer.log.Debug("intervals queued", "intervals", taskCount)

	close(importer.queue)
}

// runWorkerPool starts the workers, which import the intervals of the queue until it is closed.
// A worker that fails an interval stops the import with its error, and ends.
func (importer *ScoresImporter) runWorkerPool(stop context.CancelCauseFunc) *sync.WaitGroup {
	waitGroup := &sync.WaitGroup{}
	worker := func() {
		defer waitGroup.Done()
		for task := range importer.queue {
			if err := importer.executeImportTask(task); err != nil {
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

func (importer *ScoresImporter) executeImportTask(task ImportTask) (err error) {
	var messages []kafka.Message
	var nextErr error
	writeMessages := func(threshold int) bool {
		// A failed write stops the import, which is then retried for the whole range:
		// do not try the writer again with the event that was still folding when the write failed.
		if nextErr == nil && len(messages) != 0 && len(messages) >= threshold {
			nextErr = importer.writer.WriteMessages(context.Background(), messages...)
			messages = []kafka.Message{}
			if err == nil && nextErr != nil {
				err = nextErr
			}
		}
		return err == nil
	}
	log := importer.log.With("from", task.startDatetime, "to", task.endDatetime)
	rows, err := importer.db.Query(ScoreQuery, task.startDatetime.Format(dateFormat), task.endDatetime.Format(dateFormat))
	if err != nil {
		log.Warn("interval failed", "error", err)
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
	// like the events finished before the error: it holds only rows that were read fine.
	// First write the batch that reached the threshold, so that the last event does not make it bigger.
	writeMessages(importer.writeThreshold)
	addMessage(folder.Flush())
	writeMessages(0)
	took := time.Since(syncedAt).Round(time.Millisecond).String()
	if err != nil {
		log.Warn("interval failed", "scores", i, "events", eventCount, "took", took, "error", err)
	} else {
		log.Debug("interval imported", "scores", i, "events", eventCount, "took", took)
	}

	return
}
