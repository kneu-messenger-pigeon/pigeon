package scores

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"regexp"
	"testing"
	"time"
)

func TestConsumerGroup(t *testing.T) {
	// the offsets of the former secondary-db-scores-importer service are committed in this group
	assert.Equal(t, "secondary-db-scores-importer", ConsumerGroup)
}

func TestRun(t *testing.T) {
	var out syncBuffer
	expectedError := errors.New("expected error")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// shorter than the 8 hours chunk: one import task
	event := events.SecondaryDbLessonProcessedEvent{
		PreviousSecondaryDatabaseDatetime: time.Date(2023, 4, 10, 4, 0, 0, 0, time.Local),
		CurrentSecondaryDatabaseDatetime:  time.Date(2023, 4, 10, 10, 0, 0, 0, time.Local),
		Year:                              2022,
	}
	payload, _ := json.Marshal(event)
	message := kafka.Message{Key: []byte(events.SecondaryDbLessonProcessedEventName), Value: payload}

	db, dbMock, err := sqlmock.New()
	assert.NoError(t, err)
	defer db.Close()
	dbMock.ExpectQuery(regexp.QuoteMeta(ScoreQuery)).WithArgs(
		event.PreviousSecondaryDatabaseDatetime.Format(dateFormat),
		event.CurrentSecondaryDatabaseDatetime.Format(dateFormat),
	).WillReturnRows(sqlmock.NewRows(expectedColumns).AddRow(
		1, 100000, 20, 1, 99, 1, 4.5, false, time.Date(2023, 4, 10, 5, 0, 0, 0, time.Local), false,
	))

	reader := mocks.NewReaderInterface(t)
	reader.On("FetchMessage", ctx).Return(message, nil).Once()
	reader.On("CommitMessages", mock.Anything, message).Return(nil).Once()
	reader.On("FetchMessage", ctx).Return(kafka.Message{}, expectedError).Once()

	withKey := func(key string) interface{} {
		return mock.MatchedBy(func(message kafka.Message) bool { return string(message.Key) == key })
	}

	rawScoresWriter := mocks.NewWriterInterface(t)
	rawScoresWriter.On("WriteMessages", mock.Anything, withKey(events.ScoreEventName)).Return(nil).Once()

	metaEventsWriter := mocks.NewWriterInterface(t)
	metaEventsWriter.On("WriteMessages", mock.Anything, withKey(events.SecondaryDbScoreProcessedEventName)).Return(nil).Once()

	err = Run(ctx, &out, db, reader, rawScoresWriter, metaEventsWriter, 3)

	assert.Equal(t, expectedError, err)
	assert.NoError(t, dbMock.ExpectationsWereMet())
	assert.Contains(t, out.String(), "Run 3 workers")
	assert.Contains(t, out.String(), "imported 1 scores as 1 events")
}
