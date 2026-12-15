package lessons

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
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
	expectedYear := expectedEndDatetime.Year()

	event := events.SecondaryDbLoadedEvent{
		PreviousSecondaryDatabaseDatetime: expectedStartDatetime,
		CurrentSecondaryDatabaseDatetime:  expectedEndDatetime,
		Year:                              expectedYear,
	}

	payload, _ := json.Marshal(event)
	message := kafka.Message{
		// matched by the event name of its key, as a key may carry data after it
		Key:   []byte(events.SecondaryDbLoadedEventName + "-2023"),
		Value: payload,
	}

	t.Run("success process one valid message", func(t *testing.T) {
		out.Reset()
		lessonTypesList := []events.LessonType{
			{
				Id:        30,
				ShortName: "Лек",
				LongName:  "Лекція",
			},
		}

		metaEventbus := NewMockMetaEventbusInterface(t)
		metaEventbus.On("sendSecondaryDbLessonProcessedEventName", event).Return(nil)
		metaEventbus.On("sendLessonTypesList", lessonTypesList, expectedYear).Return(nil)

		reader := mocks.NewReaderInterface(t)
		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)
		reader.On("CommitMessages", matchContext, message).Return(nil)

		importer := NewMockImporterInterface(t)
		importer.On("execute", expectedStartDatetime, expectedEndDatetime, expectedYear).Return(nil)
		importer.On("importLessonTypes").Return(lessonTypesList, nil)

		eventLoop := EventLoop{
			log:          logging.NewWithoutTime(&out),
			metaEventbus: metaEventbus,
			reader:       reader,
			importer:     importer,
		}

		err := eventLoop.execute(context.Background())

		assert.Equal(t, breakLoopError, err)
		metaEventbus.AssertExpectations(t)
		reader.AssertExpectations(t)
		importer.AssertExpectations(t)

		metaEventbus.AssertNumberOfCalls(t, "sendSecondaryDbLessonProcessedEventName", 1)

		assert.Contains(t, out.String(),
			`{"level":"INFO","msg":"event received","event":"`+events.SecondaryDbLoadedEventName+`",`+
				`"from":"2023-04-10T04:00:00Z","to":"2023-04-11T04:00:00Z","year":2023}`+"\n"+
				`{"level":"INFO","msg":"event processed","event":"`+events.SecondaryDbLoadedEventName+`"}`+"\n",
		)
		assert.NotContains(t, out.String(), `"level":"WARN"`)
		assert.NotContains(t, out.String(), `"level":"ERROR"`)
	})

	t.Run("log an error on commit, and go on", func(t *testing.T) {
		lessonTypesList := make([]events.LessonType, 1)

		metaEventbus := NewMockMetaEventbusInterface(t)
		metaEventbus.On("sendSecondaryDbLessonProcessedEventName", event).Return(nil)
		metaEventbus.On("sendLessonTypesList", lessonTypesList, expectedYear).Return(nil)

		reader := mocks.NewReaderInterface(t)
		out.Reset()
		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)
		reader.On("CommitMessages", matchContext, message).Return(expectedError)

		importer := NewMockImporterInterface(t)
		importer.On("execute", expectedStartDatetime, expectedEndDatetime, expectedYear).Return(nil)
		importer.On("importLessonTypes").Return(lessonTypesList, nil)

		eventLoop := EventLoop{
			log:          logging.NewWithoutTime(&out),
			metaEventbus: metaEventbus,
			reader:       reader,
			importer:     importer,
		}

		err := eventLoop.execute(context.Background())

		assert.ErrorIs(t, err, breakLoopError)
		assert.Contains(t, out.String(), `"level":"ERROR","msg":"commit failed","module":"kafkaconsumer","consumer":"lessons.EventLoop","messages":1,"key":"`+string(message.Key)+`","error":"`+expectedError.Error()+`"}`+"\n")
		metaEventbus.AssertExpectations(t)
		reader.AssertExpectations(t)
		importer.AssertExpectations(t)

		metaEventbus.AssertNotCalled(t, "sendSecondaryDbLessonProcessedEventName")
		reader.AssertNumberOfCalls(t, "FetchMessage", 2)
		reader.AssertNumberOfCalls(t, "CommitMessages", 1)
	})

	t.Run("retry a failed import", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			lessonTypesList := make([]events.LessonType, 1)

			metaEventbus := NewMockMetaEventbusInterface(t)
			metaEventbus.On("sendLessonTypesList", lessonTypesList, expectedYear).Return(nil).Twice()
			metaEventbus.On("sendSecondaryDbLessonProcessedEventName", event).Return(nil).Once()

			reader := mocks.NewReaderInterface(t)
			reader.On("FetchMessage", matchContext).Return(message, nil).Once()
			reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)
			reader.On("CommitMessages", matchContext, message).Return(nil).Once()

			importer := NewMockImporterInterface(t)
			importer.On("importLessonTypes").Return(lessonTypesList, nil).Twice()
			importer.On("execute", expectedStartDatetime, expectedEndDatetime, expectedYear).Return(expectedError).Once()
			importer.On("execute", expectedStartDatetime, expectedEndDatetime, expectedYear).Return(nil).Once()

			eventLoop := EventLoop{
				log:          logging.NewWithoutTime(out),
				metaEventbus: metaEventbus,
				reader:       reader,
				importer:     importer,
			}

			start := time.Now()
			err := eventLoop.execute(context.Background())

			assert.ErrorIs(t, err, breakLoopError)
			assert.Equal(t, time.Second, time.Since(start))
			assert.Equal(t, 1, strings.Count(out.String(), `"msg":"event processed"`), "only the import that succeeded")
			assert.Contains(t, out.String(), `"level":"WARN","msg":"message failed, retry","module":"kafkaconsumer","consumer":"lessons.EventLoop","event":"`+events.SecondaryDbLoadedEventName+`","topic":"","partition":0,"offset":0,"attempt":1,"retry_in":"1s","error":"Expected error"}`+"\n")
			assert.Contains(t, out.String(), `"level":"INFO","msg":"message handled after retries","module":"kafkaconsumer","consumer":"lessons.EventLoop","event":"`+events.SecondaryDbLoadedEventName+`","topic":"","partition":0,"offset":0,"attempt":2}`+"\n")
		})
	})

	t.Run("skip an event that does not decode", func(t *testing.T) {
		out.Reset()
		message := kafka.Message{Key: []byte(events.SecondaryDbLoadedEventName), Value: []byte("not json")}

		metaEventbus := NewMockMetaEventbusInterface(t)

		reader := mocks.NewReaderInterface(t)
		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)
		reader.On("CommitMessages", matchContext, message).Return(nil).Once()

		importer := NewMockImporterInterface(t)

		eventLoop := EventLoop{
			log:          logging.NewWithoutTime(&out),
			metaEventbus: metaEventbus,
			reader:       reader,
			importer:     importer,
		}

		err := eventLoop.execute(context.Background())

		assert.ErrorIs(t, err, breakLoopError)
		assert.Contains(t, out.String(), `"level":"ERROR","msg":"message skipped","module":"kafkaconsumer","consumer":"lessons.EventLoop","event":"`+events.SecondaryDbLoadedEventName+`","topic":"","partition":0,"offset":0,"error":"decode `+events.SecondaryDbLoadedEventName+`: invalid character`)
		importer.AssertNotCalled(t, "importLessonTypes")
	})

	t.Run("process one ignore message", func(t *testing.T) {
		metaEventbus := NewMockMetaEventbusInterface(t)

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
			log:          logging.NewWithoutTime(&out),
			metaEventbus: metaEventbus,
			reader:       reader,
			importer:     importer,
		}

		err := eventLoop.execute(context.Background())

		importer.AssertNotCalled(t, "execute")

		assert.Equal(t, breakLoopError, err)
		metaEventbus.AssertExpectations(t)
		reader.AssertExpectations(t)
		importer.AssertExpectations(t)

		metaEventbus.AssertNotCalled(t, "sendSecondaryDbLessonProcessedEventName")
	})

	t.Run("process one ignore message", func(t *testing.T) {
		event := events.SecondaryDbScoreProcessedEvent{}
		payload, _ := json.Marshal(event)
		message := kafka.Message{
			Key:   []byte(events.SecondaryDbScoreProcessedEventName),
			Value: payload,
		}

		metaEventbus := NewMockMetaEventbusInterface(t)

		reader := mocks.NewReaderInterface(t)

		reader.On("FetchMessage", matchContext).Return(message, nil).Once()
		reader.On("FetchMessage", matchContext).Return(kafka.Message{}, breakLoopError)

		reader.On("CommitMessages", matchContext, message).Return(nil)

		importer := NewMockImporterInterface(t)

		eventLoop := EventLoop{
			log:          logging.NewWithoutTime(&out),
			metaEventbus: metaEventbus,
			reader:       reader,
			importer:     importer,
		}

		err := eventLoop.execute(context.Background())

		importer.AssertNotCalled(t, "execute")

		assert.Equal(t, breakLoopError, err)
		metaEventbus.AssertExpectations(t)
		reader.AssertExpectations(t)
		importer.AssertExpectations(t)

		metaEventbus.AssertNotCalled(t, "sendSecondaryDbLessonProcessedEventName")
	})

}
