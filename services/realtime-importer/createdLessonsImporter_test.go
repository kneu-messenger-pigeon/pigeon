package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	eventsMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	fileStorageMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/filestorage/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/services/realtime-importer/mocks"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"math/rand"
	"regexp"
	"strconv"
	"testing"
	"time"
)

var LessonsSelectExpectedColumns = []string{
	"ID", "CUSTOM_GROUP_LESSON_ID",
	"NUM_PREDM", "DATEZAN",
	"NUM_VARZAN", "HALF", "isDeleted",
}

func TestExecuteImportCreatedLesson(t *testing.T) {
	var out syncBuffer

	var matchContext = mock.MatchedBy(func(ctx context.Context) bool { return true })
	disciplineId := 215

	expectLessonEventMessage := func(expected events.LessonEvent) func(kafka.Message) bool {
		var actualEvent events.LessonEvent

		return func(message kafka.Message) bool {
			_ = json.Unmarshal(message.Value, &actualEvent)

			return assert.Equal(t, events.LessonEventName, string(message.Key)) &&
				assert.Equalf(
					t, expected, actualEvent,
					"Unexpected event: %v \n", actualEvent,
				)
		}
	}

	uintToBytes := func(i uint) []byte {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint64(b, uint64(i))
		return b
	}

	t.Run("New valid lesson", func(t *testing.T) {
		out.Reset()
		lastLessonId := 10

		expectedEvent := events.LessonEvent{
			Id:           uint(lastLessonId) + 1,
			DisciplineId: uint(disciplineId),
			TypeId:       uint8(rand.Intn(10) + 1),
			Date:         time.Date(2022, 12, 20, 14, 36, 0, 0, time.Local),
			Year:         2030,
			Semester:     2,
			IsDeleted:    false,
		}

		lessonCreatedEvent := dekanatevents.LessonCreateEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				Timestamp:     time.Now().Unix(),
				HasChanges:    true,
				LessonId:      "0",
				DisciplineId:  strconv.Itoa(int(expectedEvent.DisciplineId)),
				Semester:      strconv.Itoa(int(expectedEvent.Semester)),
			},
			TypeId:    strconv.Itoa(int(expectedEvent.TypeId)),
			Date:      "04.05.2023",
			TeacherId: "9999",
		}

		db, dbMock, _ := sqlmock.New()
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonDefaultLastIdQuery)).WithArgs(
			getTodayString(),
		).WillReturnRows(
			sqlmock.NewRows([]string{"ID"}).AddRow(strconv.Itoa(lastLessonId)),
		)
		dbMock.ExpectBegin()
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonsCreatedQuery)).WithArgs(
			lastLessonId,
		).WillReturnRows(
			sqlmock.NewRows(LessonsSelectExpectedColumns).AddRow(
				expectedEvent.Id, sql.NullInt32{},
				expectedEvent.DisciplineId, expectedEvent.Date,
				expectedEvent.TypeId, expectedEvent.Semester, expectedEvent.IsDeleted,
			),
		)
		dbMock.ExpectRollback()

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return([]byte{}, nil)
		fileStorageMock.On("Set", uintToBytes(expectedEvent.Id)).Once().Return(nil)

		writerMock := eventsMocks.NewWriterInterface(t)
		writerMock.On(
			"WriteMessages",
			matchContext,
			mock.MatchedBy(expectLessonEventMessage(expectedEvent)),
		).Return(nil)

		maxLessonIdChecked := make(chan struct{}, 1)
		editScoresMaxLessonId := mocks.NewMaxLessonIdGetterInterface(t)
		editScoresMaxLessonId.On("Get").Return(uint(0)).Run(notify(maxLessonIdChecked))

		createdLessonsImporter := &CreatedLessonsImporter{
			log:                   logging.NewWithoutTime(&out),
			db:                    db,
			cache:                 NewTimeCache(1),
			storage:               fileStorageMock,
			writer:                writerMock,
			currentYear:           NewMockCurrentYearGetter(t, expectedEvent.Year),
			editScoresMaxLessonId: editScoresMaxLessonId,
		}

		createdLessonsImporter.AddEvent(lessonCreatedEvent)

		confirmed := runExecute(createdLessonsImporter.Execute, createdLessonsImporter.GetConfirmed(), func() {
			// the first poll confirms the event; keep running until a regular tick has checked
			// the max lesson id of edited scores and the forced poll after defaultForcePollInterval happened
			waitForSignal(t, maxLessonIdChecked, "Expect check of the max lesson id of edited scores")
			assert.True(
				t, out.waitFor(`"msg":"checking created lessons"`, 2, nil),
				"Expect forced poll after defaultForcePollInterval",
			)
		})

		assert.Equalf(t, []dekanatevents.LessonCreateEvent{lessonCreatedEvent}, confirmed, "Expect that event will be confirmed")
		assert.Contains(t, out.String(), `{"level":"INFO","msg":"max lesson id taken from the DB","lesson_id":`+strconv.Itoa(lastLessonId)+`}`+"\n")
		assert.Contains(t, out.String(), `{"level":"INFO","msg":"import finished","from_lesson_id":10,"to_lesson_id":11,"lessons":1}`+"\n")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)
		fileStorageMock.AssertExpectations(t)
	})

	t.Run("LessonIdFromEditedScore", func(t *testing.T) {
		lastLessonId := 10

		expectedEvent := events.LessonEvent{
			Id:           uint(lastLessonId) + 1,
			DisciplineId: uint(disciplineId),
			TypeId:       uint8(rand.Intn(10) + 1),
			Date:         time.Date(2022, 12, 20, 14, 36, 0, 0, time.Local),
			Year:         2030,
			Semester:     2,
			IsDeleted:    false,
		}

		db, dbMock, _ := sqlmock.New()
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonDefaultLastIdQuery)).WithArgs(
			getTodayString(),
		).WillReturnRows(
			sqlmock.NewRows([]string{"ID"}).AddRow(strconv.Itoa(lastLessonId)),
		)
		dbMock.ExpectBegin()
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonsCreatedQuery)).WithArgs(
			lastLessonId,
		).WillReturnRows(
			sqlmock.NewRows(LessonsSelectExpectedColumns).AddRow(
				expectedEvent.Id, sql.NullInt32{},
				expectedEvent.DisciplineId, expectedEvent.Date,
				expectedEvent.TypeId, expectedEvent.Semester, expectedEvent.IsDeleted,
			),
		)
		dbMock.ExpectRollback()

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(nil, nil)
		fileStorageMock.On("Set", uintToBytes(expectedEvent.Id)).Once().Return(nil)

		writerMock := eventsMocks.NewWriterInterface(t)
		writerMock.On("WriteMessages", matchContext, mock.MatchedBy(expectLessonEventMessage(expectedEvent))).
			Return(nil)

		maxLessonIdChecked := make(chan struct{}, 1)
		editScoresMaxLessonId := mocks.NewMaxLessonIdGetterInterface(t)
		editScoresMaxLessonId.On("Get").Return(expectedEvent.Id).Run(notify(maxLessonIdChecked))

		createdLessonsImporter := &CreatedLessonsImporter{
			log:                   logging.NewWithoutTime(&out),
			db:                    db,
			cache:                 NewTimeCache(1),
			storage:               fileStorageMock,
			writer:                writerMock,
			currentYear:           NewMockCurrentYearGetter(t, expectedEvent.Year),
			editScoresMaxLessonId: editScoresMaxLessonId,
		}

		confirmed := runExecute(createdLessonsImporter.Execute, createdLessonsImporter.GetConfirmed(), func() {
			// the first poll imports the lesson; keep running until a regular tick has checked the max lesson id of edited scores
			waitForSignal(t, maxLessonIdChecked, "Expect check of the max lesson id of edited scores")
		})

		assert.Empty(t, confirmed, "Expect no confirmed events")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)
		fileStorageMock.AssertExpectations(t)
	})

	t.Run("VirtualGroupWithEmptyDiscipline", func(t *testing.T) {
		lastLessonId := 10

		expectedEvent := events.LessonEvent{
			Id:           uint(lastLessonId) + 1,
			DisciplineId: uint(disciplineId),
			TypeId:       uint8(rand.Intn(10) + 1),
			Date:         time.Date(2022, 12, 20, 14, 36, 0, 0, time.Local),
			Year:         2030,
			Semester:     2,
			IsDeleted:    false,
		}

		lessonCreatedEvent := dekanatevents.LessonCreateEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				Timestamp:     time.Now().Unix(),
				HasChanges:    true,
				LessonId:      "0",
				DisciplineId:  "-1",
				Semester:      "0",
			},
			TypeId:    strconv.Itoa(rand.Intn(10) + 1),
			Date:      "04.05.2023",
			TeacherId: "9999",
		}

		db, dbMock, _ := sqlmock.New()
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonDefaultLastIdQuery)).WithArgs(
			getTodayString(),
		).WillReturnRows(
			sqlmock.NewRows([]string{"ID"}).AddRow(strconv.Itoa(lastLessonId)),
		)

		customGroupLessonId := sql.NullInt32{
			Int32: 999,
			Valid: true,
		}

		dbMock.ExpectBegin()
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonsCreatedQuery)).WithArgs(
			lastLessonId,
		).WillReturnRows(
			sqlmock.NewRows(LessonsSelectExpectedColumns).
				AddRow(
					expectedEvent.Id, customGroupLessonId,
					expectedEvent.DisciplineId, expectedEvent.Date,
					expectedEvent.TypeId, expectedEvent.Semester, expectedEvent.IsDeleted,
				),
		)
		dbMock.ExpectRollback()

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(nil, nil)
		fileStorageMock.On("Set", uintToBytes(expectedEvent.Id)).Once().Return(nil)

		writerMock := eventsMocks.NewWriterInterface(t)
		writerMock.On("WriteMessages", matchContext, mock.MatchedBy(expectLessonEventMessage(expectedEvent))).
			Return(nil)

		maxLessonIdChecked := make(chan struct{}, 1)
		editScoresMaxLessonId := mocks.NewMaxLessonIdGetterInterface(t)
		editScoresMaxLessonId.On("Get").Return(uint(0)).Run(notify(maxLessonIdChecked))

		createdLessonsImporter := &CreatedLessonsImporter{
			log:                   logging.NewWithoutTime(&out),
			db:                    db,
			cache:                 NewTimeCache(1),
			storage:               fileStorageMock,
			writer:                writerMock,
			currentYear:           NewMockCurrentYearGetter(t, expectedEvent.Year),
			editScoresMaxLessonId: editScoresMaxLessonId,
		}

		createdLessonsImporter.AddEvent(lessonCreatedEvent)

		confirmed := runExecute(createdLessonsImporter.Execute, createdLessonsImporter.GetConfirmed(), func() {
			// the first poll confirms the event; keep running until a regular tick has checked the max lesson id of edited scores
			waitForSignal(t, maxLessonIdChecked, "Expect check of the max lesson id of edited scores")
		})

		assert.Equalf(t, []dekanatevents.LessonCreateEvent{lessonCreatedEvent}, confirmed, "Expect that event will be confirmed")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		fileStorageMock.AssertExpectations(t)
	})

	t.Run("Error rows and Error write to Kafka", func(t *testing.T) {
		out.Reset()
		expectedError := errors.New("expected error")

		lastLessonId := uint(10)

		expectedEvent := events.LessonEvent{
			Id:           uint(lastLessonId) + 1,
			DisciplineId: uint(disciplineId),
			TypeId:       uint8(rand.Intn(10) + 1),
			Date:         time.Date(2022, 12, 20, 14, 36, 0, 0, time.Local),
			Year:         2030,
			Semester:     2,
			IsDeleted:    false,
		}

		lessonCreatedEvent := dekanatevents.LessonCreateEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				Timestamp:     time.Now().Unix(),
				HasChanges:    true,
				LessonId:      "0",
				DisciplineId:  strconv.Itoa(int(expectedEvent.DisciplineId)),
				Semester:      strconv.Itoa(int(expectedEvent.Semester)),
			},
			TypeId:    strconv.Itoa(int(expectedEvent.TypeId)),
			Date:      "04.05.2023",
			TeacherId: "9999",
		}

		db, dbMock, _ := sqlmock.New()
		dbMock.ExpectBegin()
		dbMock.ExpectQuery(regexp.QuoteMeta(LessonsCreatedQuery)).WithArgs(
			lastLessonId,
		).WillReturnRows(
			sqlmock.NewRows(LessonsSelectExpectedColumns).AddRow(
				expectedEvent.Id, sql.NullInt32{},
				expectedEvent.DisciplineId, expectedEvent.Date,
				expectedEvent.TypeId, expectedEvent.Semester, expectedEvent.IsDeleted,
			).AddRow( // emulate row error
				999, nil,
				222, nil,
				nil, nil, nil,
			),
		)
		dbMock.ExpectRollback()

		// the write fails: the max lesson id stays, in memory and in the state file
		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(uintToBytes(lastLessonId), nil)

		writerMock := eventsMocks.NewWriterInterface(t)
		writerMock.On(
			"WriteMessages",
			matchContext,
			mock.MatchedBy(expectLessonEventMessage(expectedEvent)),
		).Return(expectedError)

		createdLessonsImporter := &CreatedLessonsImporter{
			log:         logging.NewWithoutTime(&out),
			db:          db,
			cache:       NewTimeCache(1),
			storage:     fileStorageMock,
			currentYear: NewMockCurrentYearGetter(t, expectedEvent.Year),
			writer:      writerMock,
		}

		createdLessonsImporter.AddEvent(lessonCreatedEvent)
		confirmed := executeOnce(createdLessonsImporter.Execute, createdLessonsImporter.GetConfirmed())

		assert.Empty(t, confirmed, "Expect that event will not be confirmed")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)
		fileStorageMock.AssertExpectations(t)
		fileStorageMock.AssertNotCalled(t, "Set", mock.Anything)
		assert.Equal(t, lastLessonId, createdLessonsImporter.getLessonMaxId())

		assert.Contains(t, out.String(), `{"level":"ERROR","msg":"lesson scan failed","error":"sql: Scan error`)
		assert.Contains(t, out.String(), expectedError.Error())
	})
}

func TestImportCreatedLesson(t *testing.T) {
	var out bytes.Buffer

	t.Run("Transaction Begin error", func(t *testing.T) {
		out.Reset()
		expectedError := errors.New("expected error")

		lastLessonId := uint(10)

		db, dbMock, _ := sqlmock.New()
		dbMock.ExpectBegin().WillReturnError(expectedError)

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(uintToBytes(lastLessonId), nil)

		writerMock := eventsMocks.NewWriterInterface(t)

		createdLessonsImporter := &CreatedLessonsImporter{
			log:                   logging.NewWithoutTime(&out),
			db:                    db,
			cache:                 NewTimeCache(1),
			storage:               fileStorageMock,
			writer:                writerMock,
			editScoresMaxLessonId: &MaxLessonId{},
		}

		confirmed := executeOnce(createdLessonsImporter.Execute, createdLessonsImporter.GetConfirmed())

		assert.Empty(t, confirmed, "Expect no confirmed events")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)
		writerMock.AssertNumberOfCalls(t, "WriteMessages", 0)
		fileStorageMock.AssertExpectations(t)
		fileStorageMock.AssertNumberOfCalls(t, "Set", 0)

		assert.Contains(t, out.String(), expectedError.Error())
	})
}

func TestGetMaxLessonId(t *testing.T) {
	var out bytes.Buffer

	t.Run("Fail get max Lesson id", func(t *testing.T) {
		expectedError := errors.New("expected error")

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(nil, expectedError)

		createdLessonsImporter := &CreatedLessonsImporter{
			log:     logging.NewWithoutTime(&out),
			storage: fileStorageMock,
		}

		actualLessonMaxId := createdLessonsImporter.getLessonMaxId()

		assert.Contains(t, out.String(), expectedError.Error())
		assert.Equal(t, uint(1), actualLessonMaxId)
	})
}

func TestSetMaxLessonId(t *testing.T) {
	var out bytes.Buffer

	t.Run("Fail set max Lesson id", func(t *testing.T) {
		expectedError := errors.New("expected error")
		expectedLessonMaxId := uint(20)

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Set", uintToBytes(expectedLessonMaxId)).Once().Return(expectedError)

		createdLessonsImporter := &CreatedLessonsImporter{
			log:     logging.NewWithoutTime(&out),
			storage: fileStorageMock,
		}

		actualError := createdLessonsImporter.setLessonMaxId(expectedLessonMaxId)

		assert.Contains(t, out.String(), expectedError.Error())
		assert.Error(t, actualError)
		assert.Equal(t, expectedError, actualError)
	})

	t.Run("Lesson max id chan", func(t *testing.T) {
		expectedLessonMaxId := uint(50)

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Set", uintToBytes(expectedLessonMaxId)).Once().Return(nil)

		createdLessonsImporter := &CreatedLessonsImporter{
			log:     logging.NewWithoutTime(&out),
			storage: fileStorageMock,
		}

		lessonMaxIdChan := createdLessonsImporter.waitForNewLessonMaxId()

		var actualLessonMaxId uint
		received := make(chan struct{})
		go func() {
			defer close(received)
			actualLessonMaxId = <-lessonMaxIdChan
		}()

		err := createdLessonsImporter.setLessonMaxId(expectedLessonMaxId)
		close(lessonMaxIdChan)
		<-received

		assert.NoError(t, err)
		assert.Equal(t, expectedLessonMaxId, actualLessonMaxId)
	})
}
