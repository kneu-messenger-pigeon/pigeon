package disciplines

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
	"strconv"
	"sync"
	"testing"
	"time"
)

var expectedQuery = `SELECT T_PD_CMS.ID, TPR_COLL.PREDMET FROM T_PD_CMS `

var expectedColumns = []string{"ID", "PREDMET"}

// executeWithin runs the import and fails the test if it does not return within 5 seconds: an import that ctx does
// not stop would otherwise hold the test for the delay of its query.
func executeWithin(
	t *testing.T, ctx context.Context, importer Importer, startDatetime time.Time, endDatetime time.Time, year int,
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

// signalQueryStart is the regexp query matcher of sqlmock, which also closes started once a query reaches the mock:
// sqlmock then waits the delay of the expectation of the query, or the end of its context.
func signalQueryStart(started chan<- struct{}) sqlmock.QueryMatcher {
	var once sync.Once
	return sqlmock.QueryMatcherFunc(func(expectedSQL, actualSQL string) error {
		once.Do(func() { close(started) })
		return sqlmock.QueryMatcherRegexp.Match(expectedSQL, actualSQL)
	})
}

func TestImporterExecute(t *testing.T) {
	var startDatetime time.Time
	var endDatetime time.Time
	var year = 2030
	var out bytes.Buffer
	var event events.DisciplineEvent

	t.Run("valid disciplines", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		rows := sqlmock.NewRows(expectedColumns)
		for i := 10; i < 16; i++ {
			// dirty name from DB, expected to be cleaned to "name <id>"
			rows = rows.AddRow(i, " name |"+strconv.Itoa(i)+" ")
		}

		dbMock.ExpectQuery(expectedQuery).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)

		var expectedName string
		messageArgumentMatcher := func(expectedIds ...uint) func(kafka.Message) bool {
			return func(message kafka.Message) bool {
				err = json.Unmarshal(message.Value, &event)
				expectedName = "name " + strconv.FormatUint(uint64(event.Id), 10)

				return assert.Equal(t, events.DisciplineEventName, string(message.Key)) &&
					assert.NoErrorf(t, err, "Failed to parse as DisciplineEvent: %v", message) &&
					assert.Containsf(
						t, expectedIds, event.Id,
						"Expected id: %v, actual: %d", expectedIds, event.Id,
					) &&
					assert.Equal(
						t, expectedName, event.Name,
						"Expected name: %s, actual: %s", expectedName, event.Name,
					) &&
					assert.Equal(t, year, event.Year)
			}
		}

		writer.On(
			"WriteMessages",
			mock.MatchedBy(func(ctx context.Context) bool { return true }),
			mock.MatchedBy(messageArgumentMatcher(10, 13)),
			mock.MatchedBy(messageArgumentMatcher(11, 14)),
			mock.MatchedBy(messageArgumentMatcher(12, 15)),
		).Return(nil)
		// End Init Writer Mock and Expectation

		importer := Importer{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
		}

		out.Reset()
		err = importer.execute(context.Background(), startDatetime, endDatetime, year)

		assert.NoError(t, err)
		assert.Regexp(t, `^\{"level":"INFO","msg":"import finished","disciplines":\d+,"took":"[^"]+"\}\n$`, out.String())

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 2)

		writer.AssertExpectations(t)
	})

	t.Run("sql error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		expectedError := errors.New("expected test error")

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		rows := sqlmock.NewRows(expectedColumns)
		for i := 10; i < 16; i++ {
			rows = rows.AddRow(i, "name "+strconv.Itoa(i))
		}

		dbMock.ExpectQuery(expectedQuery).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnError(expectedError)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)
		// End Init Writer Mock and Expectation

		importer := Importer{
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
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		expectedId := uint(20)
		expectedName := "name test disc"

		rows := sqlmock.NewRows(expectedColumns).AddRow(
			expectedId, expectedName,
		).AddRow("sadsad", nil)

		dbMock.ExpectQuery(expectedQuery).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)

		writer.On(
			"WriteMessages",
			mock.MatchedBy(func(ctx context.Context) bool { return true }),
			mock.MatchedBy(func(message kafka.Message) bool {
				err = json.Unmarshal(message.Value, &event)
				return assert.Equal(t, events.DisciplineEventName, string(message.Key)) &&
					assert.NoErrorf(t, err, "Failed to parse as DisciplineEvent: %v", message) &&
					assert.Equal(
						t, expectedId, event.Id,
						"Expected id: %v, actual: %d", expectedId, event.Id,
					) &&
					assert.Equal(
						t, expectedName, event.Name,
						"Expected name: %s, actual: %s", expectedName, event.Name,
					)
			}),
		).Return(nil)
		// End Init Writer Mock and Expectation

		importer := Importer{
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
			`^\{"level":"WARN","msg":"import failed","disciplines":\d+,"took":"[^"]+","error":"sql: Scan error on column index `,
			out.String(),
		)

		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)

		writer.AssertExpectations(t)
	})

	t.Run("writer error", func(t *testing.T) {
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		expectedError := errors.New("expected test error")

		// Start  Init DB Mock
		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}

		expectedId := 20
		expectedName := "name test disc"

		rows := sqlmock.NewRows(expectedColumns).AddRow(
			expectedId, expectedName,
		)

		dbMock.ExpectQuery(expectedQuery).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(rows)
		// End Init DB Mock

		// start Init Writer Mock and Expectation
		writer := mocks.NewWriterInterface(t)

		writer.On(
			"WriteMessages",
			mock.MatchedBy(func(ctx context.Context) bool { return true }),
			mock.Anything,
		).Return(expectedError)
		// End Init Writer Mock and Expectation

		importer := Importer{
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
		// rows.Next ends at the error, as at the end of the rows: the import fails with it, and the disciplines read
		// before it are written
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		expectedError := errors.New("expected read error")

		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}
		dbMock.ExpectQuery(expectedQuery).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(
			sqlmock.NewRows(expectedColumns).AddRow(20, "name 20").AddRow(21, "name 21").RowError(1, expectedError),
		)

		writer := mocks.NewWriterInterface(t)
		writer.On(
			"WriteMessages",
			mock.MatchedBy(func(ctx context.Context) bool { return true }),
			mock.MatchedBy(func(message kafka.Message) bool {
				err = json.Unmarshal(message.Value, &event)
				return assert.NoError(t, err) && assert.Equal(t, uint(20), event.Id)
			}),
		).Return(nil).Once()

		importer := Importer{
			log:            logging.NewWithoutTime(&out),
			db:             db,
			writer:         writer,
			writeThreshold: 3,
		}

		out.Reset()
		err = importer.execute(context.Background(), startDatetime, endDatetime, year)

		assert.Equal(t, expectedError, err)
		assert.Regexp(t,
			`^\{"level":"WARN","msg":"import failed","disciplines":1,"took":"[^"]+","error":"expected read error"\}\n$`,
			out.String(),
		)
		err = dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
	})

	t.Run("import cancelled during the query", func(t *testing.T) {
		// ctx is done once the query has started: the query is cancelled, and the import returns ctx.Err() at once,
		// whatever the cause of the end of ctx: the consumer takes context.Canceled as no failure of the event
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 6, 4, 0, 0, 0, time.Local)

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
				db, dbMock, err := sqlmock.New(sqlmock.QueryMatcherOption(signalQueryStart(started)))
				if err != nil {
					log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
				}
				dbMock.ExpectQuery(expectedQuery).WithArgs(
					startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
				).WillDelayFor(time.Minute).WillReturnRows(sqlmock.NewRows(expectedColumns).AddRow(10, "name"))

				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(nil)
				go func() {
					<-started
					cancel(testCase.cause)
				}()

				var cancelOut bytes.Buffer
				importer := Importer{
					log:            logging.NewWithoutTime(&cancelOut),
					db:             db,
					writer:         mocks.NewWriterInterface(t),
					writeThreshold: 3,
				}

				err = executeWithin(t, ctx, importer, startDatetime, endDatetime, year)

				assert.Equal(t, context.Canceled, err)
				err = dbMock.ExpectationsWereMet()
				assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
				assert.Regexp(t,
					`^\{"level":"DEBUG","msg":"import cancelled","disciplines":0,"took":"[^"]+",`+
						`"error":"`+sqlmock.ErrCancelled.Error()+`"\}\n$`,
					cancelOut.String(),
				)
				assert.NotContains(t, cancelOut.String(), `"level":"WARN"`)
				assert.NotContains(t, cancelOut.String(), `"msg":"import finished"`)
			})
		}
	})

	t.Run("import cancelled during a write", func(t *testing.T) {
		// ctx is done while the first discipline is written, and that write succeeds: the disciplines read after it
		// are not written, which kafka-go would send all the same with the cancelled context
		startDatetime = time.Date(2023, 3, 5, 4, 0, 0, 0, time.Local)
		endDatetime = time.Date(2023, 3, 6, 4, 0, 0, 0, time.Local)

		db, dbMock, err := sqlmock.New()
		if err != nil {
			log.Fatalf("an error '%s' was not expected when opening a mock database connection", err)
		}
		dbMock.ExpectQuery(expectedQuery).WithArgs(
			startDatetime.Format(dateFormat), endDatetime.Format(dateFormat),
		).WillReturnRows(sqlmock.NewRows(expectedColumns).AddRow(10, "name 10").AddRow(11, "name 11").AddRow(12, "name 12"))

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", mock.Anything, mock.Anything).Return(nil).Once().Run(func(args mock.Arguments) {
			cancel()
			assert.ErrorIs(t, args.Get(0).(context.Context).Err(), context.Canceled, "the write has the context of the import")
		})

		var cancelOut bytes.Buffer
		importer := Importer{
			log:            logging.NewWithoutTime(&cancelOut),
			db:             db,
			writer:         writer,
			writeThreshold: 1,
		}

		err = executeWithin(t, ctx, importer, startDatetime, endDatetime, year)

		assert.Equal(t, context.Canceled, err)
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)
		// the second discipline is read, or its read is cut: either way the import is cut after it
		assert.Regexp(t,
			`^\{"level":"DEBUG","msg":"import cancelled","disciplines":2,"took":"[^"]+","error":"context canceled"\}\n$`,
			cancelOut.String(),
		)
	})

	t.Run("db ping fails", func(t *testing.T) {
		expectedErr := errors.New("ping error")

		db, dbMock, _ := sqlmock.New(sqlmock.MonitorPingsOption(true))
		dbMock.ExpectPing().WillReturnError(expectedErr)

		importer := Importer{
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

func TestCleanName(t *testing.T) {
	testCases := map[string]string{
		"Наноекономіка":                  "Наноекономіка",
		"  Наноекономіка ":               "Наноекономіка",
		"Іноземна мова | English":        "Іноземна мова English",
		"Іноземна мова|English":          "Іноземна мова English",
		"| Іноземна  мова \t|| English|": "Іноземна мова English",
		"|": "",
	}

	for input, expected := range testCases {
		assert.Equal(t, expected, cleanName(input), "input: %q", input)
	}
}
