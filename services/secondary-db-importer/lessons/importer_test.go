package lessons

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"log"
	"math/rand"
	"regexp"
	"sync"
	"testing"
	"time"
)

var expectedColumns = []string{"ID", "NUM_PREDM", "DATEZAN", "NUM_VARZAN", "HALF", "isDeleted"}

// executeWithin runs the import and fails the test if it does not return within 5 seconds: an import that ctx does
// not stop would otherwise hold the test for the delay of its query.
func executeWithin(
	t *testing.T, ctx context.Context, importer *LessonsImporter, startDatetime time.Time, endDatetime time.Time, year int,
) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- importer.execute(ctx, startDatetime, endDatetime, year)
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("execute did not return within 5 seconds")
		return nil
	}
}

// signalQueryStart is the regexp query matcher of sqlmock, which also closes started once query reaches the mock:
// sqlmock then waits the delay of the expectation of the query, or the end of its context.
func signalQueryStart(started chan<- struct{}, query string) sqlmock.QueryMatcher {
	var once sync.Once
	return sqlmock.QueryMatcherFunc(func(expectedSQL, actualSQL string) error {
		if actualSQL == query {
			once.Do(func() { close(started) })
		}
		return sqlmock.QueryMatcherRegexp.Match(expectedSQL, actualSQL)
	})
}

func TestImporterExecute(t *testing.T) {
	var startDatetime time.Time
	var endDatetime time.Time
	var year = 2030
	var out bytes.Buffer
	var event events.LessonEvent
	var matchContext = mock.MatchedBy(func(ctx context.Context) bool { return true })

	t.Run("valid lessons", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		expectedSqlStartDatetime := time.Date(2023, 3, 5-AdditionalDateRangeInDays, 0, 0, 0, 0, time.Local)

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		expectedEvents := make([]events.LessonEvent, 0)
		rows := sqlmock.NewRows(expectedColumns)
		for i := uint(100); i < 115; i++ {
			event = events.LessonEvent{
				Id:           i,
				DisciplineId: 99,
				TypeId:       uint8(rand.Intn(10) + 1),
				Date:         time.Date(2022, 12, 20, 14, 36, 0, 0, time.Local),
				Year:         year,
				Semester:     uint8(rand.Intn(2) + 1),
				IsDeleted:    i%7 == 3,
			}

			rows = rows.AddRow(
				event.Id, event.DisciplineId, event.Date,
				event.TypeId, event.Semester, event.IsDeleted,
			)

			expectedEvents = append(expectedEvents, event)
		}

		dbMock.ExpectQuery(regexp.QuoteMeta(LessonQuery)).WithArgs(
			expectedSqlStartDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)

		chunkSize := 3

		messageArgumentMatcher := func(offset int) func(kafka.Message) bool {
			argumentExpectedEvent := make([]events.LessonEvent, 0)
			for i := offset; i < len(expectedEvents); i += chunkSize {
				argumentExpectedEvent = append(argumentExpectedEvent, expectedEvents[i])
			}

			return func(message kafka.Message) bool {
				err = json.Unmarshal(message.Value, &event)

				return assert.Equal(t, events.LessonEventName, string(message.Key)) &&
					assert.NoErrorf(t, err, "Failed to parse as DisciplineEvent: %v", message) &&
					assert.Containsf(
						t, argumentExpectedEvent, event,
						"Unexpected event: %v \n", event,
					)
			}
		}

		writer.On(
			"WriteMessages",
			matchContext,
			mock.MatchedBy(messageArgumentMatcher(0)),
			mock.MatchedBy(messageArgumentMatcher(1)),
			mock.MatchedBy(messageArgumentMatcher(2)),
		).Return(nil)
		// End Init Writer Mock and Expectation

		importer := LessonsImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: chunkSize,
		}

		out.Reset()
		err = importer.execute(context.Background(), startDatetime, endDatetime, year)

		assert.NoError(t, err)
		assert.Regexp(t, `^\{"level":"INFO","msg":"import finished","lessons":15,"took":"[^"]+"\}\n$`, out.String())

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 5)

		writer.AssertExpectations(t)
	})

	t.Run("sql error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		expectedSqlStartDatetime := time.Date(2023, 3, 5-AdditionalDateRangeInDays, 0, 0, 0, 0, time.Local)

		expectedError := errors.New("expected test error")

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		dbMock.ExpectQuery(regexp.QuoteMeta(LessonQuery)).WithArgs(
			expectedSqlStartDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnError(expectedError)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)
		// End Init Writer Mock and Expectation

		importer := LessonsImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
		}

		err = importer.execute(context.Background(), startDatetime, endDatetime, year)

		assert.Error(t, err)
		assert.Equal(t, expectedError, err)

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 0)
	})

	t.Run("row error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 0, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		expectedSqlStartDatetime := time.Date(2023, 3, 5-AdditionalDateRangeInDays, 0, 0, 0, 0, time.Local)

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		expectedId := uint(20)
		rows := sqlmock.NewRows(expectedColumns).AddRow(
			expectedId, 999, time.Time{}, 1, 1, false,
		).AddRow(
			21, nil, time.Time{}, 1, nil, false,
		)

		dbMock.ExpectQuery(regexp.QuoteMeta(LessonQuery)).WithArgs(
			expectedSqlStartDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)

		writer.On(
			"WriteMessages",
			matchContext,
			mock.MatchedBy(func(message kafka.Message) bool {
				err = json.Unmarshal(message.Value, &event)
				return assert.Equal(t, events.LessonEventName, string(message.Key)) &&
					assert.NoErrorf(t, err, "Failed to parse as DisciplineEvent: %v", message) &&
					assert.Equal(
						t, expectedId, event.Id,
						"Expected id: %v, actual: %d", expectedId, event.Id,
					)
			}),
		).Return(nil)
		// End Init Writer Mock and Expectation

		importer := LessonsImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
		}

		out.Reset()
		err = importer.execute(context.Background(), startDatetime, endDatetime, year)

		assert.Error(t, err)
		assert.ErrorContains(t, err, "sql: Scan error on column index ")
		assert.Regexp(t,
			`^\{"level":"WARN","msg":"import failed","lessons":\d+,"took":"[^"]+","error":"sql: Scan error on column index `,
			out.String(),
		)

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)

		writer.AssertExpectations(t)
	})

	t.Run("writer error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 0, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		expectedSqlStartDatetime := time.Date(2023, 3, 5-AdditionalDateRangeInDays, 0, 0, 0, 0, time.Local)
		expectedError := errors.New("expected test error")

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		expectedId := uint(20)
		rows := sqlmock.NewRows(expectedColumns).AddRow(
			expectedId, 999, time.Time{}, 1, 1, false,
		)

		dbMock.ExpectQuery(regexp.QuoteMeta(LessonQuery)).WithArgs(
			expectedSqlStartDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)

		writer.On(
			"WriteMessages",
			matchContext,
			mock.Anything,
		).Return(expectedError)
		// End Init Writer Mock and Expectation

		importer := LessonsImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 1,
		}

		err = importer.execute(context.Background(), startDatetime, endDatetime, year)

		assert.Error(t, err)
		assert.Equal(t, expectedError, err)

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)

		writer.AssertExpectations(t)
	})

	t.Run("read error", func(t *testing.T) {
		// rows.Next ends at the error, as at the end of the rows: the import fails with it, and the lessons read before
		// it are written
		startDatetime = time.Date(2023, 3, 5, 0, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		expectedSqlStartDatetime := time.Date(2023, 3, 5-AdditionalDateRangeInDays, 0, 0, 0, 0, time.Local)
		expectedError := errors.New("expected read error")

		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonQuery)).WithArgs(
			expectedSqlStartDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(
			sqlmock.NewRows(expectedColumns).
				AddRow(20, 999, time.Time{}, 1, 1, false).
				AddRow(21, 999, time.Time{}, 1, 1, false).
				RowError(1, expectedError),
		)

		writer := mocks.NewWriterInterface(t)
		writer.On(
			"WriteMessages",
			matchContext,
			mock.MatchedBy(func(message kafka.Message) bool {
				err = json.Unmarshal(message.Value, &event)
				return assert.NoError(t, err) && assert.Equal(t, uint(20), event.Id)
			}),
		).Return(nil).Once()

		importer := LessonsImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
		}

		out.Reset()
		err = importer.execute(context.Background(), startDatetime, endDatetime, year)

		assert.Equal(t, expectedError, err)
		assert.Regexp(t,
			`^\{"level":"WARN","msg":"import failed","lessons":1,"took":"[^"]+","error":"expected read error"\}\n$`,
			out.String(),
		)
		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
	})

	t.Run("import cancelled during the query", func(t *testing.T) {
		// ctx is done once the query has started: the query is cancelled, and the import returns ctx.Err() at once,
		// whatever the cause of the end of ctx: the consumer takes context.Canceled as no failure of the event
		startDatetime = time.Date(2023, 3, 5, 0, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)

		testCases := []struct {
			name  string
			cause error
		}{
			{name: "cancelled"},
			{name: "cancelled with a cause", cause: errors.New("stopped by the test")},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				started := make(chan struct{})
				db, dbMock, err := sqlmock.New(sqlmock.QueryMatcherOption(signalQueryStart(started, LessonQuery)))
				if err != nil {
					log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
				}
				dbMock.ExpectQuery(regexp.QuoteMeta(LessonQuery)).WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
					WillDelayFor(time.Minute).
					WillReturnRows(sqlmock.NewRows(expectedColumns).AddRow(20, 999, time.Time{}, 1, 1, false))

				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(nil)
				go func() {
					<-started
					cancel(testCase.cause)
				}()

				var cancelOut bytes.Buffer
				importer := LessonsImporter{
					log:            logging.NewWithoutTime(&cancelOut),
					db:             db,
					writer:         mocks.NewWriterInterface(t),
					writeThreshold: 3,
				}

				err = executeWithin(t, ctx, &importer, startDatetime, endDatetime, year)

				assert.Equal(t, context.Canceled, err)
				err = dbMock.ExpectationsWereMet()
				assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
				assert.Regexp(t,
					`^\{"level":"DEBUG","msg":"import cancelled","lessons":0,"took":"[^"]+",`+
						`"error":"`+sqlmock.ErrCancelled.Error()+`"\}\n$`,
					cancelOut.String(),
				)
				assert.NotContains(t, cancelOut.String(), `"level":"WARN"`)
				assert.NotContains(t, cancelOut.String(), `"msg":"import finished"`)
			})
		}
	})

	t.Run("import cancelled during a write", func(t *testing.T) {
		// ctx is done while the first lesson is written, and that write succeeds: the lessons read after it are not
		// written, which kafka-go would send all the same with the cancelled context
		startDatetime = time.Date(2023, 3, 5, 0, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)

		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonQuery)).WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnRows(
			sqlmock.NewRows(expectedColumns).
				AddRow(20, 999, time.Time{}, 1, 1, false).
				AddRow(21, 999, time.Time{}, 1, 1, false).
				AddRow(22, 999, time.Time{}, 1, 1, false),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", mock.Anything, mock.Anything).Return(nil).Once().Run(func(args mock.Arguments) {
			cancel()
			assert.ErrorIs(t, args.Get(0).(context.Context).Err(), context.Canceled, "the write has the context of the import")
		})

		var cancelOut bytes.Buffer
		importer := LessonsImporter{
			log:            logging.NewWithoutTime(&cancelOut),
			db:             db,
			writer:         writer,
			writeThreshold: 1,
		}

		err = executeWithin(t, ctx, &importer, startDatetime, endDatetime, year)

		assert.Equal(t, context.Canceled, err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)
		// the second lesson is read, or its read is cut: either way the import is cut after it
		assert.Regexp(t,
			`^\{"level":"DEBUG","msg":"import cancelled","lessons":2,"took":"[^"]+","error":"context canceled"\}\n$`,
			cancelOut.String(),
		)
	})

	t.Run("db ping fails", func(t *testing.T) {
		expectedErr := errors.New("ping error")

		db, dbMock, _ := sqlmock.New(sqlmock.MonitorPingsOption(true))
		dbMock.ExpectPing().WillReturnError(expectedErr)

		importer := LessonsImporter{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         nil,
			writeThreshold: 3,
		}

		err := importer.execute(context.Background(), startDatetime, endDatetime, year)

		assert.Error(t, err)
		assert.Equal(t, expectedErr, err)
	})

}

func TestImportLessonsType(t *testing.T) {
	columns := []string{"ID", "NUM_PREDM", "DATEZAN"}
	t.Run("valid lesson types", func(t *testing.T) {
		var out bytes.Buffer

		// Start  Init DB Mock
		db, dbMock, _ := sqlmock.New()

		importer := LessonsImporter{
			log: logging.NewWithoutTime(&out),
			db:  db,
		}

		expectedLessonType := events.LessonType{
			Id:        65,
			ShortName: "Лек",
			LongName:  "Лекція",
		}

		// dirty names from DB, expected to be cleaned
		rows := sqlmock.NewRows(columns).AddRow(
			expectedLessonType.Id, " Лек| ", "| Лекція  ",
		)

		dbMock.ExpectQuery(regexp.QuoteMeta(LessonTypesQuery)).WillReturnRows(rows)

		actualLessonTypes, actualErr := importer.importLessonTypes(context.Background())

		assert.Equal(t, []events.LessonType{expectedLessonType}, actualLessonTypes)
		assert.NoError(t, actualErr)
	})

	t.Run("error lesson types", func(t *testing.T) {
		var out bytes.Buffer
		expectedError := errors.New("expected test error")
		// Start  Init DB Mock
		db, dbMock, _ := sqlmock.New()
		importer := LessonsImporter{
			log: logging.NewWithoutTime(&out),
			db:  db,
		}

		dbMock.ExpectQuery(regexp.QuoteMeta(LessonTypesQuery)).WillReturnError(expectedError)
		actualLessonTypes, actualErr := importer.importLessonTypes(context.Background())

		assert.Nil(t, actualLessonTypes)
		assert.Error(t, actualErr)
		assert.Equal(t, expectedError, actualErr)
	})

	t.Run("read error lesson types", func(t *testing.T) {
		// a list that a read error ends is not the list: it is not returned as one
		var out bytes.Buffer
		expectedError := errors.New("expected read error")
		db, dbMock, _ := sqlmock.New()
		importer := LessonsImporter{
			log: logging.NewWithoutTime(&out),
			db:  db,
		}

		dbMock.ExpectQuery(regexp.QuoteMeta(LessonTypesQuery)).WillReturnRows(
			sqlmock.NewRows(columns).AddRow(65, "Лек", "Лекція").AddRow(66, "Пр", "Практичне").RowError(1, expectedError),
		)
		_, actualErr := importer.importLessonTypes(context.Background())

		assert.Equal(t, expectedError, actualErr)
		assert.NoError(t, dbMock.ExpectationsWereMet())
	})

	t.Run("lesson types cancelled during the query", func(t *testing.T) {
		// ctx is done once the query has started: the query is cancelled, and ctx.Err() is returned at once
		var out bytes.Buffer
		started := make(chan struct{})
		db, dbMock, _ := sqlmock.New(sqlmock.QueryMatcherOption(signalQueryStart(started, LessonTypesQuery)))
		importer := LessonsImporter{
			log: logging.NewWithoutTime(&out),
			db:  db,
		}
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonTypesQuery)).
			WillDelayFor(time.Minute).WillReturnRows(sqlmock.NewRows(columns).AddRow(65, "Лек", "Лекція"))

		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		go func() {
			<-started
			cancel(errors.New("stopped by the test"))
		}()

		type result struct {
			list []events.LessonType
			err  error
		}
		done := make(chan result, 1)
		go func() {
			list, err := importer.importLessonTypes(ctx)
			done <- result{list, err}
		}()
		select {
		case actual := <-done:
			assert.Nil(t, actual.list)
			assert.Equal(t, context.Canceled, actual.err)
		case <-time.After(5 * time.Second):
			t.Fatal("importLessonTypes did not return within 5 seconds")
		}
		assert.NoError(t, dbMock.ExpectationsWereMet())
		assert.Empty(t, out.String())
	})
}

func TestCleanName(t *testing.T) {
	testCases := map[string]string{
		"Лекція":                     "Лекція",
		" Лекція  ":                  "Лекція",
		"Практичне | заняття":        "Практичне заняття",
		"Практичне|заняття":          "Практичне заняття",
		"| Практичне  \t|| заняття|": "Практичне заняття",
		"|": "",
	}

	for input, expected := range testCases {
		assert.Equal(t, expected, cleanName(input), "input: %q", input)
	}
}
