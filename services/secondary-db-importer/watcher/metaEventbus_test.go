package watcher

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
	"testing"
	"time"
)

func TestSendSecondaryDbLoadedEvent(t *testing.T) {
	loc := time.Local
	previousDatetime := time.Date(2023, 9, 1, 4, 0, 0, 0, loc)
	currentDatetime := time.Date(2023, 9, 2, 4, 0, 0, 0, loc)

	expectedError := errors.New("some error")

	payload, _ := json.Marshal(events.SecondaryDbLoadedEvent{
		CurrentSecondaryDatabaseDatetime:  currentDatetime,
		PreviousSecondaryDatabaseDatetime: previousDatetime,
		Year:                              currentDatetime.Year(),
	})

	expectedMessage := kafka.Message{
		Key:   []byte(events.SecondaryDbLoadedEventName),
		Value: payload,
	}

	t.Run("Success send", func(t *testing.T) {
		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", context.Background(), expectedMessage).Return(nil)

		out := &bytes.Buffer{}

		eventbus := MetaEventbus{
			writer: writer,
			log:    logging.NewWithoutTime(out),
		}
		err := eventbus.sendSecondaryDbLoadedEvent(currentDatetime, previousDatetime, currentDatetime.Year())

		assert.NoErrorf(t, err, "Not expect for error")
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)

		assert.Equal(t,
			`{"level":"INFO","msg":"event sent","event":"`+events.SecondaryDbLoadedEventName+`",`+
				`"from":"`+previousDatetime.Format(time.RFC3339Nano)+`","to":"`+currentDatetime.Format(time.RFC3339Nano)+`","year":2023}`+"\n",
			out.String(),
		)
	})

	t.Run("Empty previous datetime send", func(t *testing.T) {
		p, _ := json.Marshal(events.SecondaryDbLoadedEvent{
			CurrentSecondaryDatabaseDatetime:  currentDatetime,
			PreviousSecondaryDatabaseDatetime: time.Date(currentDatetime.Year(), 8, 1, 0, 0, 0, 0, currentDatetime.Location()),
			Year:                              currentDatetime.Year(),
		})

		expected := kafka.Message{
			Key:   []byte(events.SecondaryDbLoadedEventName),
			Value: p,
		}

		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", context.Background(), expected).Return(nil)

		out := &bytes.Buffer{}

		eventbus := MetaEventbus{
			writer: writer,
			log:    logging.NewWithoutTime(out),
		}
		err := eventbus.sendSecondaryDbLoadedEvent(currentDatetime, time.Time{}, currentDatetime.Year())

		assert.NoErrorf(t, err, "Not expect for error")
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)

		from := time.Date(currentDatetime.Year(), 8, 1, 0, 0, 0, 0, currentDatetime.Location())
		assert.Contains(t, out.String(), `"from":"`+from.Format(time.RFC3339Nano)+`"`)
	})

	t.Run("Failed send", func(t *testing.T) {
		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", context.Background(), expectedMessage).Return(expectedError)

		out := &bytes.Buffer{}
		eventbus := MetaEventbus{
			writer: writer,
			log:    logging.NewWithoutTime(out),
		}
		err := eventbus.sendSecondaryDbLoadedEvent(currentDatetime, previousDatetime, currentDatetime.Year())

		assert.Errorf(t, err, "Expect for error")
		assert.Equal(t, expectedError, err, "Got unexpected error")
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)
		assert.Empty(t, out.String(), "the check that fails logs the error")
	})
}

func TestSendCurrentYearEvent(t *testing.T) {
	expectedYear := 2050
	expectedError := errors.New("some error")

	payload, _ := json.Marshal(events.CurrentYearEvent{
		Year: expectedYear,
	})

	expectedMessage := kafka.Message{
		Key:   []byte(events.CurrentYearEventName),
		Value: payload,
	}

	t.Run("Success send", func(t *testing.T) {
		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", context.Background(), expectedMessage).Return(nil)

		out := &bytes.Buffer{}
		eventbus := MetaEventbus{
			writer: writer,
			log:    logging.NewWithoutTime(out),
		}

		err := eventbus.sendCurrentYearEvent(expectedYear)

		assert.NoErrorf(t, err, "Not expect for error")
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)

		assert.Equal(t, `{"level":"INFO","msg":"event sent","event":"`+events.CurrentYearEventName+`","year":2050}`+"\n", out.String())
	})

	t.Run("Failed send", func(t *testing.T) {
		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", context.Background(), expectedMessage).Return(expectedError)

		out := &bytes.Buffer{}
		eventbus := MetaEventbus{
			writer: writer,
			log:    logging.NewWithoutTime(out),
		}
		err := eventbus.sendCurrentYearEvent(expectedYear)

		assert.Errorf(t, err, "Expect for error")
		assert.Equal(t, expectedError, err, "Got unexpected error")
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)
		assert.Empty(t, out.String(), "the check that fails logs the error")
	})
}
