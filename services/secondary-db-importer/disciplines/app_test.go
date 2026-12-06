package disciplines

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"testing"
	"time"
)

func TestConsumerGroup(t *testing.T) {
	// the offsets of the former secondary-db-disciplines-importer service are committed in this group
	assert.Equal(t, "secondary-db-disciplines-importer", ConsumerGroup)
}

func TestRun(t *testing.T) {
	var out bytes.Buffer
	expectedError := errors.New("expected error")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	event := events.SecondaryDbLoadedEvent{
		PreviousSecondaryDatabaseDatetime: time.Date(2023, 4, 10, 4, 0, 0, 0, time.Local),
		CurrentSecondaryDatabaseDatetime:  time.Date(2023, 4, 11, 4, 0, 0, 0, time.Local),
		Year:                              2022,
	}
	payload, _ := json.Marshal(event)
	message := kafka.Message{Key: []byte(events.SecondaryDbLoadedEventName), Value: payload}

	db, dbMock, err := sqlmock.New()
	assert.NoError(t, err)
	defer db.Close()
	dbMock.ExpectQuery(expectedQuery).WithArgs(
		event.PreviousSecondaryDatabaseDatetime.Format(dateFormat),
		event.CurrentSecondaryDatabaseDatetime.Format(dateFormat),
	).WillReturnRows(sqlmock.NewRows(expectedColumns).AddRow(10, "name"))

	reader := mocks.NewReaderInterface(t)
	reader.On("FetchMessage", ctx).Return(message, nil).Once()
	reader.On("CommitMessages", mock.Anything, message).Return(nil).Once()
	reader.On("FetchMessage", ctx).Return(kafka.Message{}, expectedError).Once()

	writer := mocks.NewWriterInterface(t)
	writer.On("WriteMessages", mock.Anything, mock.MatchedBy(func(message kafka.Message) bool {
		var discipline events.DisciplineEvent
		_ = json.Unmarshal(message.Value, &discipline)
		return string(message.Key) == events.DisciplineEventName &&
			discipline == events.DisciplineEvent{Discipline: events.Discipline{Id: 10, Name: "name"}, Year: event.Year}
	})).Return(nil).Once()

	err = Run(ctx, &out, db, reader, writer)

	assert.Equal(t, expectedError, err)
	assert.NoError(t, dbMock.ExpectationsWereMet())
	assert.Contains(t, out.String(), "Send 1 disciplines")
}
