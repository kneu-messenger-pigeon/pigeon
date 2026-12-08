package scores

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"io"
	"sync"
	"time"
)

type ScoresImporter struct {
	out            io.Writer
	db             *sql.DB
	writer         events.WriterInterface
	chunkInterval  time.Duration
	writeThreshold int
	workerPoolSize int
	queue          chan ImportTask
	queueError     chan error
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

	fmt.Fprintf(
		importer.out, "Start score. Daterange %s - %s. \n",
		startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
	)

	startedAt := time.Now()

	importer.year = year

	importer.queueError = make(chan error)
	importer.queue = make(chan ImportTask)
	importer.runWorkerPool()

	importer.prepareImportTaskQueue(startDatetime, endDatetime)

	err = <-importer.queueError

	// Loki takes the level from the text: only a failed import may say "error".
	errText := ""
	if err != nil {
		errText = fmt.Sprintf(", error: %v", err)
	}
	fmt.Fprintf(
		importer.out, "Score import done%s. Finished in %v \n",
		errText, time.Since(startedAt),
	)

	return
}

func (importer *ScoresImporter) prepareImportTaskQueue(startDatetime time.Time, endDatetime time.Time) {
	chunkEndDatetime := endDatetime
	var chunkStartDatetime time.Time

	taskCount := int8(0)
	for startDatetime.Before(chunkEndDatetime) {
		chunkStartDatetime = chunkEndDatetime.Add(-importer.chunkInterval + time.Second)
		if startDatetime.After(chunkStartDatetime) || chunkStartDatetime.Sub(startDatetime) < time.Minute*30 {
			chunkStartDatetime = startDatetime
		}

		taskCount++
		importer.queue <- ImportTask{
			startDatetime: chunkStartDatetime,
			endDatetime:   chunkEndDatetime,
		}
		chunkEndDatetime = chunkStartDatetime.Add(-time.Second)
	}
	fmt.Fprintf(importer.out, "Prepared %d import tasks \n", taskCount)

	close(importer.queue)
}

func (importer *ScoresImporter) runWorkerPool() {
	waitGroup := &sync.WaitGroup{}
	errorHappened := false
	worker := func() {
		defer waitGroup.Done()
		for task := range importer.queue {
			err := importer.executeImportTask(task)
			if err != nil {
				importer.queueError <- err
				errorHappened = true
			}

			if errorHappened {
				break
			}
		}
	}

	waitGroup.Add(importer.workerPoolSize)
	go func() {
		waitGroup.Wait()
		close(importer.queueError)
	}()

	fmt.Fprintf(importer.out, "Run %d workers\n", importer.workerPoolSize)
	for i := 0; i < importer.workerPoolSize; i++ {
		go worker()
	}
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
	rows, err := importer.db.Query(ScoreQuery, task.startDatetime.Format(dateFormat), task.endDatetime.Format(dateFormat))
	if err != nil {
		fmt.Fprintf(importer.out, "Score query error %s \n", err.Error())
		return
	}
	defer rows.Close()

	fmt.Fprintf(
		importer.out, "Start import scores for interval %s - %s \n",
		task.startDatetime.Format(dateFormat), task.endDatetime.Format(dateFormat),
	)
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
	// Loki takes the level from the text: only a failed import may say "error".
	errText := ""
	if err != nil {
		errText = fmt.Sprintf(", error: %v", err)
	}
	fmt.Fprintf(
		importer.out,
		"Finish import scores for interval %s - %s: imported %d scores as %d events in %d ms%s. \n",
		task.startDatetime.Format(dateFormat), task.endDatetime.Format(dateFormat),
		i, eventCount, int(time.Since(syncedAt).Milliseconds()), errText,
	)

	return
}
