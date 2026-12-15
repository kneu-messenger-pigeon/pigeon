package scores

import (
	"context"
	"encoding/json"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"io"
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
	// the reader is closed: Run returns
	reader.On("FetchMessage", ctx).Return(kafka.Message{}, io.EOF).Once()

	withKey := func(key string) interface{} {
		return mock.MatchedBy(func(message kafka.Message) bool { return string(message.Key) == key })
	}

	rawScoresWriter := mocks.NewWriterInterface(t)
	rawScoresWriter.On("WriteMessages", mock.Anything, withKey(events.ScoreEventName)).Return(nil).Once()

	metaEventsWriter := mocks.NewWriterInterface(t)
	metaEventsWriter.On("WriteMessages", mock.Anything, withKey(events.SecondaryDbScoreProcessedEventName)).Return(nil).Once()

	err = Run(ctx, logging.NewWithoutTime(&out), db, reader, rawScoresWriter, metaEventsWriter, 3)

	assert.ErrorIs(t, err, io.EOF)
	assert.NoError(t, dbMock.ExpectationsWereMet())
	assert.Contains(t, out.String(), `{"level":"DEBUG","msg":"workers started","workers":3}`+"\n")
	assert.Contains(t, out.String(), `"scores":1,"events":1,"took":"`)
}
