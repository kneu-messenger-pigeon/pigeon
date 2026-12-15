package disciplines

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestEventLoopExecute(t *testing.T) {
	var out bytes.Buffer

	expectedError := errors.New("Expected error")
	// the reader is closed: the loop ends
	breakLoopError := io.EOF
	matchContext := mock.MatchedBy(func(ctx context.Context) bool { return true })

	expectedStartDatetime := time.Date(2023, 4, 10, 4, 0, 0, 0, time.UTC)
	expectedEndDatetime := time.Date(2023, 4, 11, 4, 0, 0, 0, time.UTC)
	expectedYear := 2030

	event := events.SecondaryDbLoadedEvent{
		PreviousSecondaryDatabaseDatetime: expectedStartDatetime,
		CurrentSecondaryDatabaseDatetime:  expectedEndDatetime,
		Year:                              expectedYear,
	}

	payload, _ := json.Marshal(event)
	message := kafka.Message{
		// matched by the event name of its key, as a key may carry data after it
		Key:   []byte(events.SecondaryDbLoadedEventName + "-2030"),
		Value: payload,
	}

	t.Run("success process one valid message", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		reader := mocks.NewReaderInterface(t)
		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)
		reader.On("CommitMessages", matchContext, message).Return(nil)

		importer := NewMockImporterInterface(t)
		// the import has the context of the event loop, which the shutdown cancels
		importer.On("execute", ctx, expectedStartDatetime, expectedEndDatetime, expectedYear).Return(nil)

		eventLoop := EventLoop{
			log:      logging.NewWithoutTime(&out),
			reader:   reader,
			importer: importer,
		}

		err := eventLoop.execute(ctx)

		assert.Equal(t, breakLoopError, err)
		reader.AssertExpectations(t)
		importer.AssertExpectations(t)
		assert.Contains(t, out.String(),
			`{"level":"INFO","msg":"event received","event":"`+events.SecondaryDbLoadedEventName+`",`+
				`"from":"2023-04-10T04:00:00Z","to":"2023-04-11T04:00:00Z","year":2030}`+"\n",
		)
	})

	t.Run("log an error on commit, and go on", func(t *testing.T) {
		reader := mocks.NewReaderInterface(t)
		out.Reset()
		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)
		reader.On("CommitMessages", matchContext, message).Return(expectedError)

		importer := NewMockImporterInterface(t)
		importer.On("execute", matchContext, expectedStartDatetime, expectedEndDatetime, expectedYear).Return(nil)

		eventLoop := EventLoop{
			log:      logging.NewWithoutTime(&out),
			reader:   reader,
			importer: importer,
		}

		err := eventLoop.execute(context.Background())

		assert.ErrorIs(t, err, breakLoopError)
		assert.Contains(t, out.String(), `"level":"ERROR","msg":"commit failed","module":"kafkaconsumer","consumer":"disciplines.EventLoop","messages":1,"key":"`+string(message.Key)+`","error":"`+expectedError.Error()+`"}`+"\n")
		reader.AssertExpectations(t)
		importer.AssertExpectations(t)

		reader.AssertNumberOfCalls(t, "FetchMessage", 2)
		reader.AssertNumberOfCalls(t, "CommitMessages", 1)
	})

	t.Run("retry a failed import", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			reader := mocks.NewReaderInterface(t)
			reader.On("FetchMessage", matchContext).Return(message, nil).Once()
			reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)
			reader.On("CommitMessages", matchContext, message).Return(nil).Once()

			importer := NewMockImporterInterface(t)
			importer.On("execute", matchContext, expectedStartDatetime, expectedEndDatetime, expectedYear).Return(expectedError).Once()
			importer.On("execute", matchContext, expectedStartDatetime, expectedEndDatetime, expectedYear).Return(nil).Once()

			eventLoop := EventLoop{
				log:      logging.NewWithoutTime(out),
				reader:   reader,
				importer: importer,
			}

			start := time.Now()
			err := eventLoop.execute(context.Background())

			assert.ErrorIs(t, err, breakLoopError)
			assert.Equal(t, time.Second, time.Since(start))
			assert.Contains(t, out.String(), `"level":"WARN","msg":"message failed, retry","module":"kafkaconsumer","consumer":"disciplines.EventLoop","event":"`+events.SecondaryDbLoadedEventName+`","topic":"","partition":0,"offset":0,"attempt":1,"retry_in":"1s","error":"Expected error"}`+"\n")
			assert.Contains(t, out.String(), `"level":"INFO","msg":"message handled after retries","module":"kafkaconsumer","consumer":"disciplines.EventLoop","event":"`+events.SecondaryDbLoadedEventName+`","topic":"","partition":0,"offset":0,"attempt":2}`+"\n")
		})
	})

	t.Run("shutdown during an import", func(t *testing.T) {
		// the shutdown stops the import: the consumer neither retries the event nor logs it as failed, and leaves it
		// uncommitted, to fetch again after the restart
		var out bytes.Buffer
		started := make(chan struct{})
		db, dbMock, err := sqlmock.New(sqlmock.QueryMatcherOption(signalQueryStart(started)))
		assert.NoError(t, err)
		defer db.Close()
		dbMock.ExpectQuery(expectedQuery).WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillDelayFor(time.Minute).WillReturnRows(sqlmock.NewRows(expectedColumns).AddRow(10, "name"))

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			<-started
			cancel()
		}()

		reader := mocks.NewReaderInterface(t)
		reader.On("FetchMessage", matchContext).Return(message, nil).Once()

		eventLoop := EventLoop{
			log:    logging.NewWithoutTime(&out),
			reader: reader,
			importer: Importer{
				log:            logging.NewWithoutTime(&out),
				db:             db,
				writer:         mocks.NewWriterInterface(t),
				writeThreshold: 100,
			},
		}

		err = eventLoop.execute(ctx)

		assert.NoError(t, err)
		assert.NoError(t, dbMock.ExpectationsWereMet())
		reader.AssertNumberOfCalls(t, "FetchMessage", 1)
		reader.AssertNumberOfCalls(t, "CommitMessages", 0)
		assert.Equal(t, 1, strings.Count(out.String(), `"msg":"event received"`), "no retry")
		assert.Contains(t, out.String(), `{"level":"DEBUG","msg":"import cancelled","disciplines":0,`)
		assert.NotContains(t, out.String(), `"msg":"import finished"`)
		assert.NotContains(t, out.String(), `"level":"WARN"`)
		assert.NotContains(t, out.String(), `"level":"ERROR"`)
	})

	t.Run("skip an event that does not decode", func(t *testing.T) {
		out.Reset()
		message := kafka.Message{Key: []byte(events.CurrentYearEventName), Value: []byte("not json")}

		reader := mocks.NewReaderInterface(t)
		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)
		reader.On("CommitMessages", matchContext, message).Return(nil).Once()

		importer := NewMockImporterInterface(t)

		eventLoop := EventLoop{
			log:      logging.NewWithoutTime(&out),
			reader:   reader,
			importer: importer,
		}

		err := eventLoop.execute(context.Background())

		assert.ErrorIs(t, err, breakLoopError)
		assert.Contains(t, out.String(), `"level":"ERROR","msg":"message skipped","module":"kafkaconsumer","consumer":"disciplines.EventLoop","event":"`+events.CurrentYearEventName+`","topic":"","partition":0,"offset":0,"error":"decode `+events.CurrentYearEventName+`: invalid character`)
		importer.AssertNumberOfCalls(t, "execute", 0)
	})

	t.Run("process one ignore message", func(t *testing.T) {
		ignoreEvent := events.SecondaryDbScoreProcessedEvent{}
		payload, _ = json.Marshal(ignoreEvent)
		message = kafka.Message{
			Key:   []byte(events.SecondaryDbScoreProcessedEventName),
			Value: payload,
		}

		reader := mocks.NewReaderInterface(t)

		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)

		reader.On("CommitMessages", matchContext, message).Return(nil)

		importer := NewMockImporterInterface(t)

		eventLoop := EventLoop{
			log:      logging.NewWithoutTime(&out),
			reader:   reader,
			importer: importer,
		}

		err := eventLoop.execute(context.Background())

		importer.AssertNumberOfCalls(t, "execute", 0)

		assert.Equal(t, breakLoopError, err)
		reader.AssertExpectations(t)
		importer.AssertExpectations(t)
	})

	t.Run("skip an event with no start time", func(t *testing.T) {
		out.Reset()
		payload, _ := json.Marshal(events.SecondaryDbLoadedEvent{Year: expectedYear})
		message := kafka.Message{
			Key:   []byte(events.SecondaryDbLoadedEventName),
			Value: payload,
		}

		reader := mocks.NewReaderInterface(t)

		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)

		reader.On("CommitMessages", matchContext, message).Return(nil)

		importer := NewMockImporterInterface(t)

		eventLoop := EventLoop{
			log:      logging.NewWithoutTime(&out),
			reader:   reader,
			importer: importer,
		}

		err := eventLoop.execute(context.Background())

		importer.AssertNumberOfCalls(t, "execute", 0)

		assert.Equal(t, breakLoopError, err)
		assert.Contains(t, out.String(),
			`{"level":"INFO","msg":"event without a start time skipped","event":"`+events.SecondaryDbLoadedEventName+`","year":2030}`+"\n",
		)
		assert.NotContains(t, out.String(), `"msg":"event received"`)
		reader.AssertExpectations(t)
		importer.AssertExpectations(t)
	})

}

func TestGetDatetimeRangeFromEvent(t *testing.T) {
	var out bytes.Buffer
	eventLoop := EventLoop{
		log:      logging.NewWithoutTime(&out),
		reader:   nil,
		importer: nil,
	}

	t.Run("Check SecondaryDbLoadedEvent", func(t *testing.T) {
		expectedStartDatetime := time.Date(2023, 4, 10, 4, 0, 0, 0, time.UTC)
		expectedEndDatetime := time.Date(2023, 4, 11, 4, 0, 0, 0, time.UTC)

		event := events.SecondaryDbLoadedEvent{
			PreviousSecondaryDatabaseDatetime: expectedStartDatetime,
			CurrentSecondaryDatabaseDatetime:  expectedEndDatetime,
			Year:                              expectedEndDatetime.Year(),
		}

		payload, _ := json.Marshal(event)
		message := kafka.Message{
			Key:   []byte(events.SecondaryDbLoadedEventName),
			Value: payload,
		}

		actualStartDatetime, actualEndDatetime, year, err := eventLoop.getDatetimeRangeFromEvent(message)
		assert.NoError(t, err)

		assert.Equal(t, expectedStartDatetime, actualStartDatetime)
		assert.Equal(t, expectedEndDatetime, actualEndDatetime)
		assert.Equal(t, year, expectedEndDatetime.Year())
	})

	t.Run("Check CurrentYearEventName", func(t *testing.T) {
		now := time.Now()
		expectedStartDatetime := time.Date(2022, 8, 1, 0, 0, 0, 0, time.Local)
		expectedEndDatetime := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location())

		event := events.CurrentYearEvent{
			Year: 2024,
		}

		payload, _ := json.Marshal(event)
		message := kafka.Message{
			Key:   []byte(events.CurrentYearEventName),
			Value: payload,
		}

		actualStartDatetime, actualEndDatetime, year, err := eventLoop.getDatetimeRangeFromEvent(message)
		assert.NoError(t, err)

		assert.Equal(t, expectedStartDatetime, actualStartDatetime)
		assert.Equal(t, expectedEndDatetime, actualEndDatetime)
		assert.Equal(t, year, event.Year)
	})

	t.Run("Check invalid events", func(t *testing.T) {
		for _, key := range []string{events.SecondaryDbLoadedEventName, events.CurrentYearEventName} {
			message := kafka.Message{
				Key:   []byte(key),
				Value: []byte("not json"),
			}

			actualStartDatetime, actualEndDatetime, year, err := eventLoop.getDatetimeRangeFromEvent(message)

			assert.True(t, actualStartDatetime.IsZero(), key)
			assert.True(t, actualEndDatetime.IsZero(), key)
			assert.Empty(t, year, key)
			assert.ErrorIs(t, err, kafkaconsumer.ErrPermanent, key)
			assert.ErrorContains(t, err, "decode "+key+": invalid character", key)
		}
	})

}
