package clientframework

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	eventsMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"sync"
	"testing"
	"time"
)

func TestKafkaConsumerProcessor_Execute(t *testing.T) {
	matchContext := mock.MatchedBy(func(ctx context.Context) bool { return true })

	t.Run("Two iteration and Commit", func(t *testing.T) {
		out := &bytes.Buffer{}

		event := events.UserAuthorizedEvent{
			Client:       "test",
			ClientUserId: "999",
			StudentId:    999,
		}

		payload, _ := json.Marshal(event)
		message := kafka.Message{
			Key:   []byte(events.UserAuthorizedEventName),
			Value: payload,
		}

		ctx, cancel := context.WithCancel(context.Background())

		handler := mocks.NewEventHandlerInterface(t)
		handler.On("GetExpectedMessageKey").Return(events.UserAuthorizedEventName)
		handler.On("GetExpectedEventType").Return(&events.UserAuthorizedEvent{})
		handler.On("Handle", &event).Once().Return(nil)
		handler.On("Commit").Return(nil)

		reader := eventsMocks.NewReaderInterface(t)

		reader.On("FetchMessage", matchContext).Once().Return(message, nil)
		reader.On("FetchMessage", matchContext).Once().Return(func(_ context.Context) kafka.Message {
			cancel()
			return kafka.Message{}
		}, nil)

		reader.On("CommitMessages", matchContext, message, kafka.Message{}).Return(nil)

		processor := KafkaConsumerProcessor{
			log:     logging.NewWithoutTime(out).With("component", "test consumer"),
			reader:  reader,
			handler: handler,
		}

		wg := sync.WaitGroup{}
		wg.Add(1)
		processor.Execute(ctx, &wg)

		// kafkaconsumer logs to the logger of the processor
		assert.Equal(
			t,
			`{"level":"INFO","msg":"consumer started","component":"test consumer","consumer":"*mocks.EventHandlerInterface"}`+"\n"+
				`{"level":"DEBUG","msg":"committed","component":"test consumer","module":"kafkaconsumer","consumer":"*mocks.EventHandlerInterface","messages":2}`+"\n"+
				`{"level":"INFO","msg":"consumer stopped","component":"test consumer","consumer":"*mocks.EventHandlerInterface"}`+"\n",
			out.String(),
		)
	})

	t.Run("Emulate write error", func(t *testing.T) {
		expectedError := errors.New("expected error")

		out := &bytes.Buffer{}

		event := events.UserAuthorizedEvent{
			Client:       "test",
			ClientUserId: "999",
			StudentId:    999,
		}

		payload, _ := json.Marshal(event)
		message := kafka.Message{
			Key:   []byte(events.UserAuthorizedEventName),
			Value: payload,
		}

		ctx, cancel := context.WithCancel(context.Background())

		handler := mocks.NewEventHandlerInterface(t)
		handler.On("Handle", &event).Once().Return(nil)
		handler.On("GetExpectedMessageKey").Return(events.UserAuthorizedEventName)
		handler.On("GetExpectedEventType").Return(&events.UserAuthorizedEvent{})
		handler.On("Commit").Return(expectedError)

		reader := eventsMocks.NewReaderInterface(t)

		reader.On("FetchMessage", matchContext).Once().Return(func(_ context.Context) kafka.Message {
			cancel()
			return message
		}, nil)

		connector := KafkaConsumerProcessor{
			log:             logging.NewWithoutTime(out),
			commitThreshold: 1,
			reader:          reader,
			handler:         handler,
		}

		wg := sync.WaitGroup{}
		wg.Add(1)
		connector.Execute(ctx, &wg)

		assert.Contains(
			t, out.String(),
			`{"level":"ERROR","msg":"commit failed","module":"kafkaconsumer","consumer":"*mocks.EventHandlerInterface",`+
				`"messages":1,"key":"`+events.UserAuthorizedEventName+`","error":"expected error"}`+"\n",
		)
	})

	t.Run("Emulate writer init error", func(t *testing.T) {
		out := &bytes.Buffer{}

		handler := mocks.NewEventHandlerInterface(t)
		handler.On("GetExpectedMessageKey").Return("")
		handler.On("GetExpectedEventType").Return(&events.UserAuthorizedEvent{}).Maybe()

		reader := eventsMocks.NewReaderInterface(t)

		connector := KafkaConsumerProcessor{
			log:     logging.NewWithoutTime(out),
			reader:  reader,
			handler: handler,
		}

		wg := sync.WaitGroup{}
		wg.Add(1)

		ctx, fetchCancel := context.WithTimeout(context.Background(), time.Millisecond)
		connector.Execute(ctx, &wg)
		fetchCancel()

		reader.AssertNumberOfCalls(t, "FetchMessage", 0)
		reader.AssertNumberOfCalls(t, "CommitMessages", 0)
		handler.AssertNumberOfCalls(t, "Handle", 0)

		assert.Empty(t, out.String())
	})
}

func TestKafkaConsumerProcessor_Disable(t *testing.T) {
	out := &bytes.Buffer{}

	handler := mocks.NewEventHandlerInterface(t)
	handler.On("GetExpectedMessageKey").Return("UserAuthorizedEvent")
	handler.On("GetExpectedEventType").Return(&events.UserAuthorizedEvent{}).Maybe()

	reader := eventsMocks.NewReaderInterface(t)

	connector := KafkaConsumerProcessor{
		log:     logging.NewWithoutTime(out),
		reader:  reader,
		handler: handler,
	}

	connector.Disable()

	wg := sync.WaitGroup{}
	wg.Add(1)

	start := time.Now()
	ctx, fetchCancel := context.WithTimeout(context.Background(), time.Second)
	connector.Execute(ctx, &wg)
	fetchCancel()

	executionTime := time.Now().Sub(start)

	assert.Less(t, executionTime, time.Millisecond*100)
}

func TestKafkaConsumerProcessor_Close(t *testing.T) {
	reader := eventsMocks.NewReaderInterface(t)
	reader.On("Close").Return(nil).Once()

	processor := KafkaConsumerProcessor{reader: reader}

	assert.NoError(t, processor.Close())
}
