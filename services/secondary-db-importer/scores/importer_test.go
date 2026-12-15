package scores

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"log"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var expectedColumns = []string{
	"ID", "STUDENT_ID", "LESSON_ID", "LESSON_PART", "DISCIPLINE_ID", "SEMESTER",
	"SCORE", "IS_ABSENT", "REGDATE", "IS_DELETED",
}

// scoreRows returns the rows of T_EV_9 the events are read from: one row per half, in the order of the events.
func scoreRows(scoreEvents ...events.ScoreEvent) *sqlmock.Rows {
	rows := sqlmock.NewRows(expectedColumns)
	for _, event := range scoreEvents {
		for _, part := range event.Parts {
			rows.AddRow(
				part.Id, event.StudentId, event.LessonId, part.LessonPart, event.DisciplineId, event.Semester,
				part.Value, part.IsAbsent, part.UpdatedAt, part.IsDeleted,
			)
		}
	}
	return rows
}

// expectBatches expects one WriteMessages call per batch, in this order, with as many messages as the batch has events.
// It returns the events the calls carried, decoded, to compare with the batches once the import is done.
func expectBatches(
	t *testing.T, writer *mocks.WriterInterface, writeErr error, batches ...[]events.ScoreEvent,
) *[][]events.ScoreEvent {
	matchContext := mock.MatchedBy(func(ctx context.Context) bool { return true })
	written := &[][]events.ScoreEvent{}
	for _, batch := range batches {
		arguments := []interface{}{matchContext}
		for range batch {
			arguments = append(arguments, mock.Anything)
		}

		writer.On("WriteMessages", arguments...).Return(writeErr).Once().Run(func(args mock.Arguments) {
			writtenBatch := make([]events.ScoreEvent, 0)
			for _, argument := range args[1:] {
				message := argument.(kafka.Message)
				var event events.ScoreEvent
				assert.Equal(t, events.ScoreEventName, string(message.Key))
				assert.NoErrorf(t, json.Unmarshal(message.Value, &event), "Failed to parse as ScoreEvent: %v", message)
				writtenBatch = append(writtenBatch, event)
			}
			*written = append(*written, writtenBatch)
		})
	}
	return written
}

// assertBatches compares the written batches with the expected ones. All events of an import task carry one SyncedAt,
// the time the task started: the expected events take it from the first written event.
func assertBatches(t *testing.T, expected [][]events.ScoreEvent, written [][]events.ScoreEvent, startedAt time.Time) {
	if !assert.NotEmpty(t, written) || !assert.NotEmpty(t, written[0]) {
		return
	}
	syncedAt := written[0][0].SyncedAt
	assert.Falsef(t, syncedAt.Before(startedAt), "SyncedAt %v is before the import started at %v", syncedAt, startedAt)
	for _, batch := range expected {
		for i := range batch {
			batch[i].SyncedAt = syncedAt
		}
	}
	assert.Equal(t, expected, written)
}

// executeWithin runs the import and fails the test if it does not return within 5 seconds:
// a worker pool that deadlocks would otherwise hold the test until the timeout of go test.
func executeWithin(t *testing.T, importer *ScoresImporter, startDatetime time.Time, endDatetime time.Time, year int) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- importer.execute(startDatetime, endDatetime, year)
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("execute did not return within 5 seconds")
		return nil
	}
}

func TestImporterExecute(t *testing.T) {
	var startDatetime time.Time
	var endDatetime time.Time
	var out syncBuffer
	var expectedError = errors.New("expected test error")
	var year = 2030

	updatedAt := time.Date(2023, 3, 4, 10, 0, 0, 0, time.Local)
	scorePart := func(id uint, lessonPart uint8, value events.ScoreValue) events.ScorePart {
		return events.ScorePart{
			Id:         id,
			LessonPart: lessonPart,
			ScoreValue: value,
			UpdatedAt:  updatedAt.Add(time.Duration(id) * time.Millisecond),
		}
	}
	scoreEvent := func(studentId uint, lessonId uint, parts ...events.ScorePart) events.ScoreEvent {
		return events.ScoreEvent{
			ScoreHeader: events.ScoreHeader{
				StudentId:    studentId,
				LessonId:     lessonId,
				DisciplineId: 99,
				Year:         year,
				Semester:     2,
				ScoreSource:  events.Secondary,
			},
			Parts: parts,
		}
	}

	t.Run("grouped scores", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 4, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 4, 12, 0, 0, 0, time.Local)

		// one student's both halves, his next lesson with the second half only,
		// then other students on the same lessons, which differ from their neighbours by the student only
		firstStudentLesson20 := scoreEvent(
			100001, 20,
			scorePart(1, 1, events.ScoreValue{Value: 4.5}), scorePart(2, 2, events.ScoreValue{IsAbsent: true}),
		)
		firstStudentLesson21 := scoreEvent(100001, 21, scorePart(3, 2, events.ScoreValue{Value: 2}))
		secondStudentLesson21 := scoreEvent(
			100002, 21,
			scorePart(4, 1, events.ScoreValue{Value: 1.5}), scorePart(5, 2, events.ScoreValue{IsDeleted: true}),
		)
		thirdStudentLesson21 := scoreEvent(100003, 21, scorePart(6, 1, events.ScoreValue{Value: 3, IsDeleted: true}))

		// the last event of each case has no next row to finish it: it comes from the flush after the rows.
		// imported is the log of the task: it counts the rows read and the events written apart,
		// as the halves of a lesson are two rows of one event
		testCases := []struct {
			name           string
			writeThreshold int
			batches        [][]events.ScoreEvent
			imported       string
		}{
			{
				name:           "both halves of a lesson in one event",
				writeThreshold: 3,
				batches:        [][]events.ScoreEvent{{firstStudentLesson20}},
				imported:       `"scores":2,"events":1,"took":"`,
			},
			{
				name:           "a single half",
				writeThreshold: 3,
				batches:        [][]events.ScoreEvent{{firstStudentLesson21}},
				imported:       `"scores":1,"events":1,"took":"`,
			},
			{
				name:           "adjacent lessons and students",
				writeThreshold: 10,
				batches: [][]events.ScoreEvent{
					{firstStudentLesson20, firstStudentLesson21, secondStudentLesson21, thirdStudentLesson21},
				},
				imported: `"scores":6,"events":4,"took":"`,
			},
			{
				// the threshold is reached when the first half of secondStudentLesson21 is read,
				// and the batch is written before its second half: the batch ends between events all the same
				name:           "write threshold between the halves of a lesson",
				writeThreshold: 2,
				batches: [][]events.ScoreEvent{
					{firstStudentLesson20, firstStudentLesson21},
					{secondStudentLesson21, thirdStudentLesson21},
				},
				imported: `"scores":6,"events":4,"took":"`,
			},
			{
				// the threshold is reached when the last row is read: the flushed event goes in the next batch
				name:           "write threshold reached by the last row",
				writeThreshold: 2,
				batches: [][]events.ScoreEvent{
					{firstStudentLesson20, firstStudentLesson21},
					{thirdStudentLesson21},
				},
				imported: `"scores":4,"events":3,"took":"`,
			},
		}

		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				var readEvents []events.ScoreEvent
				for _, batch := range testCase.batches {
					readEvents = append(readEvents, batch...)
				}

				db, dbMock, err := sqlmock.New()
				if err != nil {
					log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
				}
				dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(
					startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
				).WillReturnRows(scoreRows(readEvents...))

				writer := mocks.NewWriterInterface(t)
				written := expectBatches(t, writer, nil, testCase.batches...)

				// the output of this case only: the same counts logged by an earlier case must not pass for it
				var caseOut syncBuffer
				importer := ScoresImporter{
					log:            logging.NewWithoutTime(&caseOut),
					db:             db,
					writer:         writer,
					writeThreshold: testCase.writeThreshold,
					workerPoolSize: 1,
					chunkInterval:  time.Hour * 8,
				}

				startedAt := time.Now()
				err = importer.execute(startDatetime, endDatetime, year)

				assert.NoError(t, err)
				err = dbMock.ExpectationsWereMet()
				assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
				assertBatches(t, testCase.batches, *written, startedAt)
				assert.Contains(t, caseOut.String(), `"msg":"interval imported","from":"`+startDatetime.Format(time.RFC3339Nano)+`","to":"`+endDatetime.Format(time.RFC3339Nano)+`",`+testCase.imported)
				assert.Contains(t, caseOut.String(), `{"level":"INFO","msg":"import finished","took":"`)
				assert.NotContains(t, caseOut.String(), `"level":"WARN"`)
				assert.NotContains(t, caseOut.String(), `"level":"ERROR"`)
			})
		}
	})

	t.Run("no scores", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 4, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 4, 12, 0, 0, 0, time.Local)

		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}
		dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(scoreRows())

		writer := mocks.NewWriterInterface(t)

		importer := ScoresImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
			workerPoolSize: 1,
			chunkInterval:  time.Hour * 8,
		}

		err = importer.execute(startDatetime, endDatetime, year)

		assert.NoError(t, err)
		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNotCalled(t, "WriteMessages")
		assert.Contains(t, out.String(), `"msg":"interval imported","from":"`+startDatetime.Format(time.RFC3339Nano)+`","to":"`+endDatetime.Format(time.RFC3339Nano)+`","scores":0,"events":0,"took":"`)
	})

	t.Run("sql error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 10, 0, 0, 0, time.Local)

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnError(expectedError)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)
		// End Init Writer Mock and Expectation

		importer := ScoresImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
			workerPoolSize: 1,
			chunkInterval:  time.Hour * 8,
		}

		err = importer.execute(startDatetime, endDatetime, year)

		assert.Error(t, err)
		assert.Equal(t, expectedError, err)

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 0)
	})

	t.Run("row error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 6, 0, 0, 0, time.Local)

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		// the row before the error is still folding when the error comes: it is flushed and written
		readEvent := scoreEvent(224455, 111, scorePart(20, 1, events.ScoreValue{Value: 2}))
		rows := scoreRows(readEvent).AddRow(
			21, nil, 111, 2, nil, 1,
			2, -33, time.Time{}, nil,
		)

		rows.RowError(1, expectedError)

		dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)
		expectedBatches := [][]events.ScoreEvent{{readEvent}}
		written := expectBatches(t, writer, nil, expectedBatches...)
		// End Init Writer Mock and Expectation

		importer := ScoresImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
			workerPoolSize: 1,
			chunkInterval:  time.Hour * 8,
		}

		startedAt := time.Now()
		err = importer.execute(startDatetime, endDatetime, year)

		assert.Error(t, err)
		assert.ErrorIs(t, expectedError, err)

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)
		assertBatches(t, expectedBatches, *written, startedAt)
	})

	t.Run("scan error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 6, 0, 0, 0, time.Local)

		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		// finishedEvent is written in the loop before the error, foldingEvent is flushed after it,
		// and the row after the failed one is not read
		finishedEvent := scoreEvent(224455, 111, scorePart(20, 1, events.ScoreValue{Value: 2}))
		foldingEvent := scoreEvent(224455, 112, scorePart(21, 1, events.ScoreValue{Value: 3}))
		rows := scoreRows(finishedEvent, foldingEvent).AddRow(
			22, nil, 112, 2, 99, 2,
			2, false, updatedAt, false,
		).AddRow(
			23, 224456, 111, 1, 99, 2,
			2, false, updatedAt, false,
		)

		dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)

		writer := mocks.NewWriterInterface(t)
		expectedBatches := [][]events.ScoreEvent{{finishedEvent}, {foldingEvent}}
		written := expectBatches(t, writer, nil, expectedBatches...)

		// a buffer of its own: "intervals queued" may come after the failure, as the worker runs
		var scanOut syncBuffer
		importer := ScoresImporter{
			log:            logging.NewWithoutTime(&scanOut),
			db:             db,
			writer:         writer,
			writeThreshold: 1,
			workerPoolSize: 1,
			chunkInterval:  time.Hour * 8,
		}

		startedAt := time.Now()
		err = importer.execute(startDatetime, endDatetime, year)

		assert.ErrorContains(t, err, "converting NULL to uint is unsupported")
		assert.Regexp(t, `\{"level":"WARN","msg":"interval failed","from":"[^"]+","to":"[^"]+","scores":\d+,"events":\d+,"took":"[^"]+","error":"[^\n]*converting NULL to uint is unsupported"\}\n`, scanOut.String())
		assert.NotContains(t, scanOut.String(), `"msg":"import finished"`)

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 2)
		assertBatches(t, expectedBatches, *written, startedAt)
	})

	t.Run("writer error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 10, 0, 0, 0, time.Local)

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		// the write of the first event fails while the second is folding: neither the second nor the third is written
		firstEvent := scoreEvent(224455, 111, scorePart(20, 1, events.ScoreValue{Value: 2}))
		rows := scoreRows(
			firstEvent,
			scoreEvent(224455, 112, scorePart(21, 1, events.ScoreValue{Value: 3})),
			scoreEvent(224455, 113, scorePart(22, 1, events.ScoreValue{Value: 4})),
		)

		dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)
		expectedBatches := [][]events.ScoreEvent{{firstEvent}}
		written := expectBatches(t, writer, expectedError, expectedBatches...)
		// End Init Writer Mock and Expectation

		importer := ScoresImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 1,
			workerPoolSize: 1,
			chunkInterval:  time.Hour * 8,
		}

		startedAt := time.Now()
		err = importer.execute(startDatetime, endDatetime, year)

		assert.Error(t, err)
		assert.Equal(t, expectedError, err)

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)
		assertBatches(t, expectedBatches, *written, startedAt)
	})

	t.Run("failed interval stops the queue", func(t *testing.T) {
		// 9 intervals of 8 hours for one worker, as after a downtime: the first fails, and the others are not queued
		startDatetime = time.Date(2023, 3, 1, 0, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 4, 0, 0, 0, 0, time.Local)

		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}
		dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(
			endDatetime.Add(-time.Hour*8+time.Second).Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnError(expectedError)

		writer := mocks.NewWriterInterface(t)

		var failOut syncBuffer
		importer := ScoresImporter{
			log:            logging.NewWithoutTime(&failOut),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
			workerPoolSize: 1,
			chunkInterval:  time.Hour * 8,
		}

		err = executeWithin(t, &importer, startDatetime, endDatetime, year)

		assert.Equal(t, expectedError, err)
		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		assert.Equal(t, 1, strings.Count(failOut.String(), `"msg":"interval failed"`))
		assert.Contains(t, failOut.String(), `{"level":"DEBUG","msg":"intervals queued","intervals":1}`+"\n")
		assert.NotContains(t, failOut.String(), `"msg":"import finished"`)
	})

	t.Run("failed intervals of several workers", func(t *testing.T) {
		// each worker takes an interval and fails it, the workers at once; with as many intervals as workers,
		// the workers after the first one had nobody to take their error, and with more, the queue was stuck too
		const workers = 3
		for _, days := range []int{1, 3} {
			t.Run(fmt.Sprintf("%d intervals", days*workers), func(t *testing.T) {
				startDatetime = time.Date(2023, 3, 4, 0, 0, 0, 0, time.Local)
				endDatetime = startDatetime.AddDate(0, 0, days)

				db, dbMock, err := sqlmock.New()
				if err != nil {
					log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
				}
				for i := uint(0); i < workers; i++ {
					dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnRows(
						scoreRows(scoreEvent(224455, 111+i, scorePart(20+i, 1, events.ScoreValue{Value: 2}))),
					)
				}

				// the writes fail together, once each worker has taken its interval
				var arrived sync.WaitGroup
				arrived.Add(workers)
				writer := mocks.NewWriterInterface(t)
				writer.On("WriteMessages", mock.Anything, mock.Anything).Return(expectedError).Times(workers).Run(
					func(mock.Arguments) {
						arrived.Done()
						arrived.Wait()
					},
				)

				var failOut syncBuffer
				importer := ScoresImporter{
					log:            logging.NewWithoutTime(&failOut),
					db:             db,
					writer:         writer,
					writeThreshold: 1,
					workerPoolSize: workers,
					chunkInterval:  time.Hour * 8,
				}

				goroutines := runtime.NumGoroutine()
				err = executeWithin(t, &importer, startDatetime, endDatetime, year)

				assert.Equal(t, expectedError, err)
				// the goroutines of the import end with it: wait a little for those on their way out
				for deadline := time.Now().Add(time.Second); runtime.NumGoroutine() > goroutines && time.Now().Before(deadline); {
					time.Sleep(time.Millisecond)
				}
				assert.LessOrEqual(t, runtime.NumGoroutine(), goroutines, "goroutines left by the import")

				err = dbMock.ExpectationsWereMet()
				assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
				assert.Equal(t, workers, strings.Count(failOut.String(), `"msg":"interval failed"`))
				assert.Contains(t, failOut.String(), `{"level":"DEBUG","msg":"intervals queued","intervals":3}`+"\n")
				assert.NotContains(t, failOut.String(), `"msg":"import finished"`)
			})
		}
	})

	t.Run("more intervals than an int8 counts", func(t *testing.T) {
		// 130 intervals of 8 hours, over 43 days, as after a long downtime or with an empty storage:
		// "intervals queued" has them all, the count does not wrap past 127
		const intervals = 130
		startDatetime = time.Date(2023, 1, 1, 0, 0, 0, 0, time.Local)
		endDatetime = startDatetime.Add(intervals * time.Hour * 8)

		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}
		for i := 0; i < intervals; i++ {
			dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnRows(scoreRows())
		}

		var countOut syncBuffer
		importer := ScoresImporter{
			log:            logging.NewWithoutTime(&countOut),
			db:             db,
			writer:         mocks.NewWriterInterface(t),
			writeThreshold: 3,
			workerPoolSize: 1,
			chunkInterval:  time.Hour * 8,
		}

		err = executeWithin(t, &importer, startDatetime, endDatetime, year)

		assert.NoError(t, err)
		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		assert.Equal(t, intervals, strings.Count(countOut.String(), `"msg":"interval imported"`))
		queued := regexp.MustCompile(`\{"level":"DEBUG","msg":"intervals queued",.*\n`).FindString(countOut.String())
		assert.Equal(t, `{"level":"DEBUG","msg":"intervals queued","intervals":130}`+"\n", queued)
		assert.Contains(t, countOut.String(), `{"level":"INFO","msg":"import finished","took":"`)
	})

	t.Run("db ping fails", func(t *testing.T) {
		expectedErr := errors.New("ping error")

		db, dbMock, _ := sqlmock.New(sqlmock.MonitorPingsOption(true))
		dbMock.ExpectPing().WillReturnError(expectedErr)

		importer := ScoresImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         nil,
			writeThreshold: 3,
			chunkInterval:  time.Hour * 8,
		}

		err := importer.execute(startDatetime, endDatetime, year)

		assert.Error(t, err)
		assert.Equal(t, expectedErr, err)
		err = dbMock.ExpectationsWereMet()
	})

}
