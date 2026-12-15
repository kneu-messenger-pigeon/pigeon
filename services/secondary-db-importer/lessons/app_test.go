package lessons

import (
	"bytes"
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
	// the offsets of the former secondary-db-lessons-importer service are committed in this group
	assert.Equal(t, "secondary-db-lessons-importer", ConsumerGroup)
}

func TestRun(t *testing.T) {
	var out bytes.Buffer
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
	dbMock.ExpectQuery(regexp.QuoteMeta(LessonTypesQuery)).WillReturnRows(
		sqlmock.NewRows([]string{"ID", "SHIRTNAME", "LONGNAME"}).AddRow(1, "Лек", "Лекція"),
	)
	dbMock.ExpectQuery(regexp.QuoteMeta(LessonQuery)).WithArgs(
		time.Date(2023, 4, 10-AdditionalDateRangeInDays, 0, 0, 0, 0, time.Local).Format(dateFormat),
		event.CurrentSecondaryDatabaseDatetime.Format(dateFormat),
	).WillReturnRows(sqlmock.NewRows(expectedColumns).AddRow(20, 999, time.Time{}, 1, 1, false))

	reader := mocks.NewReaderInterface(t)
	reader.On("FetchMessage", ctx).Return(message, nil).Once()
	reader.On("CommitMessages", mock.Anything, message).Return(nil).Once()
	// the reader is closed: Run returns
	reader.On("FetchMessage", ctx).Return(kafka.Message{}, io.EOF).Once()

	withKey := func(key string) interface{} {
		return mock.MatchedBy(func(message kafka.Message) bool { return string(message.Key) == key })
	}

	rawLessonsWriter := mocks.NewWriterInterface(t)
	rawLessonsWriter.On("WriteMessages", mock.Anything, withKey(events.LessonEventName)).Return(nil).Once()

	metaEventsWriter := mocks.NewWriterInterface(t)
	metaEventsWriter.On("WriteMessages", mock.Anything, withKey(events.LessonTypesListName)).Return(nil).Once()
	metaEventsWriter.On("WriteMessages", mock.Anything, withKey(events.SecondaryDbLessonProcessedEventName)).Return(nil).Once()

	err = Run(ctx, logging.NewWithoutTime(&out), db, reader, rawLessonsWriter, metaEventsWriter)

	assert.ErrorIs(t, err, io.EOF)
	assert.NoError(t, dbMock.ExpectationsWereMet())
	assert.Contains(t, out.String(), `{"level":"INFO","msg":"import finished","lessons":1,"took":"`)
}
