package writer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-redis/redismock/v9"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestKafkaToRedisConnector(t *testing.T) {
	matchContext := mock.MatchedBy(func(ctx context.Context) bool { return true })

	t.Run("Two iteration and commit", func(t *testing.T) {
		out := &bytes.Buffer{}

		event := events.DisciplineEvent{
			Year: 2035,
			Discipline: events.Discipline{
				Id:   1,
				Name: "test discipline name",
			},
		}

		payload, _ := json.Marshal(event)
		message := kafka.Message{
			// matched by the event name of its key, as a key may carry data after it
			Key:   []byte(events.DisciplineEventName + "-1"),
			Value: payload,
		}

		ctx, cancel := context.WithCancel(context.Background())

		redis, redisMock := redismock.NewClientMock()

		writer := NewMockWriterInterface(t)
		writer.On("setRedis", redis).Once()
		writer.On("write", &event).Once().Return(nil)
		writer.On("getExpectedMessageKey").Return(events.DisciplineEventName)
		writer.On("getExpectedEventType").Return(&events.DisciplineEvent{})

		reader := mocks.NewReaderInterface(t)

		reader.On("FetchMessage", matchContext).Once().Return(message, nil)
		reader.On("FetchMessage", matchContext).Once().Return(func(_ context.Context) kafka.Message {
			cancel()
			return kafka.Message{}
		}, nil)

		reader.On("CommitMessages", matchContext, message, kafka.Message{}).Return(nil)

		connector := KafkaToRedisConnector{
			log:    logging.NewWithoutTime(out),
			redis:  redis,
			reader: reader,
			writer: writer,
		}

		wg := sync.WaitGroup{}
		wg.Add(1)
		connector.execute(ctx, &wg)

		assert.NoError(t, redisMock.ExpectationsWereMet())
		assert.Contains(t, out.String(), `"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"*writer.MockWriterInterface","messages":2}`+"\n")
		assert.NotContains(t, out.String(), "err")
	})

	t.Run("Emulate commit error", func(t *testing.T) {
		expectedError := errors.New("expected error")

		out := &bytes.Buffer{}

		event := events.DisciplineEvent{
			Year: 2035,
			Discipline: events.Discipline{
				Id:   1,
				Name: "test discipline name",
			},
		}

		payload, _ := json.Marshal(event)
		message := kafka.Message{
			Key:   []byte(events.DisciplineEventName),
			Value: payload,
		}

		ctx, cancel := context.WithCancel(context.Background())

		redis, redisMock := redismock.NewClientMock()

		writer := NewMockWriterInterface(t)
		writer.On("setRedis", redis).Once()
		writer.On("write", &event).Once().Return(nil)
		writer.On("getExpectedMessageKey").Return(events.DisciplineEventName)
		writer.On("getExpectedEventType").Return(&events.DisciplineEvent{})

		reader := mocks.NewReaderInterface(t)

		reader.On("FetchMessage", matchContext).Once().Return(func(_ context.Context) kafka.Message {
			cancel()
			return message
		}, nil)

		reader.On("CommitMessages", matchContext, message).Return(expectedError)

		connector := KafkaToRedisConnector{
			log:    logging.NewWithoutTime(out),
			redis:  redis,
			reader: reader,
			writer: writer,
		}

		wg := sync.WaitGroup{}
		wg.Add(1)
		connector.execute(ctx, &wg)

		assert.NoError(t, redisMock.ExpectationsWereMet())
		assert.Contains(t, out.String(), `"level":"ERROR","msg":"commit failed","module":"kafkaconsumer","consumer":"*writer.MockWriterInterface","messages":1,"key":"`+string(message.Key)+`","error":"expected error"}`+"\n")
	})

	t.Run("Emulate write error", func(t *testing.T) {
		expectedError := errors.New("expected error")

		out := &bytes.Buffer{}

		event := events.DisciplineEvent{
			Year: 2035,
			Discipline: events.Discipline{
				Id:   1,
				Name: "test discipline name",
			},
		}

		payload, _ := json.Marshal(event)
		message := kafka.Message{
			Key:   []byte(events.DisciplineEventName),
			Value: payload,
		}

		ctx, cancel := context.WithCancel(context.Background())

		redis, redisMock := redismock.NewClientMock()

		writer := NewMockWriterInterface(t)
		writer.On("setRedis", redis).Once()
		writer.On("write", &event).Once().Return(expectedError)
		writer.On("getExpectedMessageKey").Return(events.DisciplineEventName)
		writer.On("getExpectedEventType").Return(&events.DisciplineEvent{})

		reader := mocks.NewReaderInterface(t)

		reader.On("FetchMessage", matchContext).Once().Return(func(_ context.Context) kafka.Message {
			cancel()
			return message
		}, nil)

		connector := KafkaToRedisConnector{
			log:    logging.NewWithoutTime(out),
			redis:  redis,
			reader: reader,
			writer: writer,
		}

		wg := sync.WaitGroup{}
		wg.Add(1)
		connector.execute(ctx, &wg)

		assert.NoError(t, redisMock.ExpectationsWereMet())
		reader.AssertNumberOfCalls(t, "CommitMessages", 0)

		assert.Contains(t, out.String(), expectedError.Error())
	})

	t.Run("Retry a failed write before the next message", func(t *testing.T) {
		redis, redisMock := redismock.NewClientMock()
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			event := events.DisciplineEvent{Year: 2035, Discipline: events.Discipline{Id: 1, Name: "test discipline name"}}
			payload, _ := json.Marshal(event)
			message := kafka.Message{Key: []byte(events.DisciplineEventName), Value: payload, Offset: 10}
			next := kafka.Message{Key: []byte(events.DisciplineEventName), Value: payload, Offset: 11}

			ctx, cancel := context.WithCancel(context.Background())

			writer := NewMockWriterInterface(t)
			writer.On("setRedis", redis).Once()
			writer.On("getExpectedMessageKey").Return(events.DisciplineEventName)
			writer.On("getExpectedEventType").Return(&events.DisciplineEvent{})
			// Redis is down for a while: the score would be lost until the next import of the DB copy
			writer.On("write", &event).Times(3).Return(errors.New("connection refused"))
			writer.On("write", &event).Twice().Return(nil)

			reader := mocks.NewReaderInterface(t)
			reader.On("FetchMessage", matchContext).Once().Return(message, nil)
			reader.On("FetchMessage", matchContext).Once().Return(next, nil)
			reader.On("FetchMessage", matchContext).Once().Return(func(_ context.Context) kafka.Message {
				cancel()
				return kafka.Message{}
			}, context.Canceled)
			reader.On("CommitMessages", matchContext, message, next).Once().Return(nil)

			connector := KafkaToRedisConnector{log: logging.NewWithoutTime(out), redis: redis, reader: reader, writer: writer}

			wg := sync.WaitGroup{}
			wg.Add(1)
			start := time.Now()
			connector.execute(ctx, &wg)

			assert.Equal(t, (1+2+4)*time.Second, time.Since(start))
			assert.Contains(t, out.String(), `"level":"WARN","msg":"message failed, retry","module":"kafkaconsumer","consumer":"*writer.MockWriterInterface","event":"DisciplineEvent","topic":"","partition":0,"offset":10,"attempt":3,"retry_in":"4s","error":"connection refused"}`+"\n")
			assert.Contains(t, out.String(), `"level":"INFO","msg":"message handled after retries","module":"kafkaconsumer","consumer":"*writer.MockWriterInterface","event":"DisciplineEvent","topic":"","partition":0,"offset":10,"attempt":4}`+"\n")
			assert.Contains(t, out.String(), `"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"*writer.MockWriterInterface","messages":2}`+"\n")
		})
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})

	t.Run("Skip a message that does not decode", func(t *testing.T) {
		out := &bytes.Buffer{}
		message := kafka.Message{Key: []byte(events.DisciplineEventName), Value: []byte("not json")}

		ctx, cancel := context.WithCancel(context.Background())
		redis, redisMock := redismock.NewClientMock()

		writer := NewMockWriterInterface(t)
		writer.On("setRedis", redis).Once()
		writer.On("getExpectedMessageKey").Return(events.DisciplineEventName)
		writer.On("getExpectedEventType").Return(&events.DisciplineEvent{})

		reader := mocks.NewReaderInterface(t)
		reader.On("FetchMessage", matchContext).Once().Return(func(_ context.Context) kafka.Message {
			cancel()
			return message
		}, nil)
		reader.On("CommitMessages", matchContext, message).Return(nil)

		connector := KafkaToRedisConnector{log: logging.NewWithoutTime(out), redis: redis, reader: reader, writer: writer}

		wg := sync.WaitGroup{}
		wg.Add(1)
		connector.execute(ctx, &wg)

		assert.NoError(t, redisMock.ExpectationsWereMet())
		writer.AssertNumberOfCalls(t, "write", 0)
		assert.Contains(t, out.String(), `"level":"ERROR","msg":"message skipped","module":"kafkaconsumer","consumer":"*writer.MockWriterInterface","event":"DisciplineEvent","topic":"","partition":0,"offset":0,"error":"decode DisciplineEvent: invalid character`)
		assert.Contains(t, out.String(), `"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"*writer.MockWriterInterface","messages":1,"key":"DisciplineEvent"}`+"\n")
	})

	t.Run("Emulate writer init error", func(t *testing.T) {
		out := &bytes.Buffer{}

		redis, redisMock := redismock.NewClientMock()

		writer := NewMockWriterInterface(t)
		writer.On("setRedis", redis).Once()
		writer.On("getExpectedMessageKey").Return("")
		writer.On("getExpectedEventType").Return(&events.DisciplineEvent{}).Maybe()

		reader := mocks.NewReaderInterface(t)

		connector := KafkaToRedisConnector{
			log:    logging.NewWithoutTime(out),
			redis:  redis,
			reader: reader,
			writer: writer,
		}

		wg := sync.WaitGroup{}
		wg.Add(1)

		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel()
		connector.execute(ctx, &wg)

		assert.NoError(t, redisMock.ExpectationsWereMet())
		reader.AssertNumberOfCalls(t, "FetchMessage", 0)
		reader.AssertNumberOfCalls(t, "CommitMessages", 0)
		writer.AssertNumberOfCalls(t, "write", 0)

		assert.Empty(t, out.String())
	})
}
