package main

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/VictoriaMetrics/fastcache"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
	"regexp"
	"strconv"
	"testing"
	"time"
)

func TestExecuteImportDeletedScores(t *testing.T) {
	var out bytes.Buffer
	var expectedEvent events.ScoreEvent

	testScoreDelete := func(t *testing.T, lessonId int, customGroupLessonId int) {
		expectedEvent = events.ScoreEvent{
			ScoreHeader: events.ScoreHeader{
				LessonId:     uint(lessonId),
				DisciplineId: 110,
				Semester:     2,
				ScoreSource:  events.Realtime,
			},
			Parts: []events.ScorePart{{
				Id:         501,
				LessonPart: 1,
				ScoreValue: events.ScoreValue{
					Value:     3,
					IsAbsent:  false,
					IsDeleted: true,
				},
			}},
		}

		lessonDeletedEvent := dekanatevents.LessonDeletedEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				HasChanges:    true,
				Timestamp:     time.Now().Unix(),
				Semester:      strconv.Itoa(int(expectedEvent.Semester)),
			},
		}

		if customGroupLessonId != 0 {
			lessonDeletedEvent.LessonId = strconv.Itoa(customGroupLessonId)
			lessonDeletedEvent.DisciplineId = "undefined"

		} else {
			lessonDeletedEvent.LessonId = strconv.Itoa(lessonId)
			lessonDeletedEvent.DisciplineId = strconv.Itoa(int(expectedEvent.DisciplineId))
		}

		db, dbMock, _ := sqlmock.New()
		dbMock.MatchExpectationsInOrder(true)

		customGroupLessonIdCell := sql.NullInt32{
			Int32: int32(customGroupLessonId),
			Valid: customGroupLessonId != 0,
		}

		rows := scoreEventRows(customGroupLessonIdCell, expectedEvent)

		dbMock.ExpectBegin()

		if customGroupLessonId != 0 {
			dbMock.ExpectQuery(regexp.QuoteMeta(CustomGroupDeletedScoreQuery)).
				WithArgs(customGroupLessonId).
				WillReturnRows(rows)

		} else {
			dbMock.ExpectQuery(regexp.QuoteMeta(DeletedScoreQuery)).
				WithArgs(lessonId).
				WillReturnRows(rows)
		}

		dbMock.ExpectRollback()

		writerMock := mocks.NewWriterInterface(t)
		writerMock.On(
			"WriteMessages",
			matchScoreEventMessages(t, expectedEvent)...,
		).Return(nil)

		deletedLessonsImporter := &DeletedScoresImporter{
			log:         logging.NewWithoutTime(&out),
			db:          db,
			cache:       fastcache.New(1),
			writer:      writerMock,
			currentYear: NewMockCurrentYearGetter(t, expectedEvent.Year),
		}

		deletedLessonsImporter.AddEvent(lessonDeletedEvent)
		confirmed := executeOnce(deletedLessonsImporter.Execute, deletedLessonsImporter.GetConfirmed())

		assert.Equalf(t, []dekanatevents.LessonDeletedEvent{lessonDeletedEvent}, confirmed, "Expect that event will be confirmed")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)
	}

	t.Run("Score deleted - regular group", func(t *testing.T) {
		testScoreDelete(t, 130, 0)
	})

	t.Run("Score deleted - custom group", func(t *testing.T) {
		testScoreDelete(t, 220, 530180)
	})

	t.Run("Score not deleted", func(t *testing.T) {
		expectedEvent = events.ScoreEvent{
			ScoreHeader: events.ScoreHeader{
				LessonId:     130,
				DisciplineId: 110,
				Year:         2030,
				Semester:     2,
				ScoreSource:  events.Realtime,
			},
			Parts: []events.ScorePart{{
				Id:         501,
				LessonPart: 1,
				ScoreValue: events.ScoreValue{
					Value:     3,
					IsAbsent:  false,
					IsDeleted: false,
				},
			}},
		}

		lessonDeletedEvent := dekanatevents.LessonDeletedEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				Timestamp:     time.Now().Unix(),
				LessonId:      strconv.Itoa(int(expectedEvent.LessonId)),
				DisciplineId:  strconv.Itoa(int(expectedEvent.DisciplineId)),
				Semester:      strconv.Itoa(int(expectedEvent.Semester)),
			},
		}

		db, dbMock, _ := sqlmock.New()

		dbMock.ExpectBegin()
		dbMock.ExpectQuery(regexp.QuoteMeta(DeletedScoreQuery)).WithArgs(
			expectedEvent.LessonId,
		).WillReturnRows(
			scoreEventRows(sql.NullInt32{}, expectedEvent),
		)
		dbMock.ExpectRollback()

		writerMock := mocks.NewWriterInterface(t)
		writerMock.On(
			"WriteMessages",
			matchScoreEventMessages(t, expectedEvent)...,
		).Return(nil)

		deletedLessonsImporter := &DeletedScoresImporter{
			log:         logging.NewWithoutTime(&out),
			db:          db,
			cache:       fastcache.New(1),
			writer:      writerMock,
			currentYear: NewMockCurrentYearGetter(t, expectedEvent.Year),
		}

		deletedLessonsImporter.AddEvent(lessonDeletedEvent)
		confirmed := executeOnce(deletedLessonsImporter.Execute, deletedLessonsImporter.GetConfirmed())

		assert.Empty(t, confirmed, "Expect that event will not be confirmed")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)
	})

	t.Run("Error rows and Error write to Kafka", func(t *testing.T) {
		out.Reset()
		expectedError := errors.New("expected error")

		expectedEvent = events.ScoreEvent{
			ScoreHeader: events.ScoreHeader{
				LessonId:     130,
				DisciplineId: 110,
				Year:         2030,
				Semester:     2,
				ScoreSource:  events.Realtime,
			},
			Parts: []events.ScorePart{{
				Id:         501,
				LessonPart: 1,
				ScoreValue: events.ScoreValue{
					Value:     3,
					IsAbsent:  false,
					IsDeleted: false,
				},
			}},
		}

		lessonDeletedEvent := dekanatevents.LessonDeletedEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				Timestamp:     time.Now().Unix(),
				LessonId:      strconv.Itoa(int(expectedEvent.LessonId)),
				DisciplineId:  strconv.Itoa(int(expectedEvent.DisciplineId)),
				Semester:      strconv.Itoa(int(expectedEvent.Semester)),
			},
		}

		db, dbMock, _ := sqlmock.New()

		dbMock.ExpectBegin()
		dbMock.ExpectQuery(regexp.QuoteMeta(DeletedScoreQuery)).WithArgs(
			expectedEvent.LessonId,
		).WillReturnRows(
			scoreEventRows(sql.NullInt32{}, expectedEvent).AddRow(
				nil, expectedEvent.StudentId, expectedEvent.LessonId, false,
				sql.NullInt32{}, // custom group lesson id
				expectedEvent.DisciplineId, "", expectedEvent.Parts[0].Value, expectedEvent.Parts[0].IsAbsent,
				nil, expectedEvent.Parts[0].IsDeleted,
			),
		)
		dbMock.ExpectRollback()

		writerMock := mocks.NewWriterInterface(t)
		writerMock.On(
			"WriteMessages",
			matchScoreEventMessages(t, expectedEvent)...,
		).Return(expectedError)

		deletedLessonsImporter := &DeletedScoresImporter{
			log:         logging.NewWithoutTime(&out),
			db:          db,
			cache:       fastcache.New(1),
			writer:      writerMock,
			currentYear: NewMockCurrentYearGetter(t, expectedEvent.Year),
		}

		deletedLessonsImporter.AddEvent(lessonDeletedEvent)
		confirmed := executeOnce(deletedLessonsImporter.Execute, deletedLessonsImporter.GetConfirmed())

		assert.Empty(t, confirmed, "Expect that event will not be confirmed")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)

		assert.Contains(t, out.String(), `{"level":"ERROR","msg":"score scan failed","error":"sql: Scan error`)
		assert.Contains(t, out.String(), expectedError.Error())
	})
}

func TestDoPullDeletedScoresFoldsHalves(t *testing.T) {
	var out bytes.Buffer

	syncedAtRewrite := time.Now()
	syncedAtRewrite = time.Date(
		syncedAtRewrite.Year(), syncedAtRewrite.Month(), syncedAtRewrite.Day(),
		syncedAtRewrite.Hour(), syncedAtRewrite.Minute(), syncedAtRewrite.Second(),
		0, syncedAtRewrite.Location(),
	)

	header := func(studentId uint, lessonId uint) events.ScoreHeader {
		return events.ScoreHeader{
			StudentId: studentId, LessonId: lessonId, DisciplineId: 110,
			Year: 2030, Semester: 2, ScoreSource: events.Realtime,
		}
	}
	half := func(id uint, lessonPart uint8, value float32, isDeleted bool) events.ScorePart {
		return events.ScorePart{
			Id: id, LessonPart: lessonPart, ScoreValue: events.ScoreValue{Value: value, IsDeleted: isDeleted},
			UpdatedAt: syncedAtRewrite.Add(-time.Minute),
		}
	}

	// a deleted half next to a live one, a single half of an adjacent lesson,
	// and an adjacent student whose group is the last one, flushed after the rows
	expected := []events.ScoreEvent{
		{ScoreHeader: header(10, 130), Parts: []events.ScorePart{half(501, 1, 3, true), half(502, 2, 4, false)}},
		{ScoreHeader: header(10, 131), Parts: []events.ScorePart{half(503, 2, 5, false)}},
		{ScoreHeader: header(11, 130), Parts: []events.ScorePart{half(504, 1, 0, true), half(505, 2, 0, true)}},
	}

	db, dbMock, _ := sqlmock.New()
	dbMock.ExpectBegin()
	dbMock.ExpectQuery(regexp.QuoteMeta(extractInPlaceHolder(DeletedScoreQuery, 2))).
		WithArgs(130, 131).
		WillReturnRows(scoreEventRows(sql.NullInt32{}, expected...))
	dbMock.ExpectRollback()

	writerMock := mocks.NewWriterInterface(t)
	writerMock.On(
		"WriteMessages",
		matchScoreEventMessages(t, expected...)...,
	).Once().Return(nil)

	deletedScoresImporter := &DeletedScoresImporter{
		log:         logging.NewWithoutTime(&out),
		db:          db,
		cache:       fastcache.New(1),
		writer:      writerMock,
		currentYear: NewMockCurrentYearGetter(t, 2030),
	}

	assert.NoError(t, deletedScoresImporter.doPullDeletedScores(DeletedScoreQuery, []any{130, 131}))
	assert.NoError(t, dbMock.ExpectationsWereMet())

	// a lesson is confirmed deleted by any deleted row of it, whatever event the row is folded into
	assert.True(t, deletedScoresImporter.cache.Has(idToBytes(130, false)))
	assert.False(t, deletedScoresImporter.cache.Has(idToBytes(131, false)))
	assert.Contains(t, out.String(), fmt.Sprintf(`"msg":"import finished","lessons":2,"records":%d,"events":%d}`, 5, len(expected)))
}

func TestImportDeletedScoresLesson(t *testing.T) {
	var out bytes.Buffer

	t.Run("Transaction Begin error", func(t *testing.T) {

		out.Reset()
		expectedError := errors.New("expected error")

		lessonDeletedEvent := dekanatevents.LessonDeletedEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				Timestamp:     time.Now().Unix(),
				LessonId:      "130",
				DisciplineId:  "110",
				Semester:      "2",
			},
		}

		db, dbMock, _ := sqlmock.New()
		dbMock.ExpectBegin().WillReturnError(expectedError)

		writerMock := mocks.NewWriterInterface(t)

		deletedLessonsImporter := &DeletedScoresImporter{
			log:    logging.NewWithoutTime(&out),
			db:     db,
			cache:  fastcache.New(1),
			writer: writerMock,
		}

		deletedLessonsImporter.AddEvent(lessonDeletedEvent)
		confirmed := executeOnce(deletedLessonsImporter.Execute, deletedLessonsImporter.GetConfirmed())

		assert.Empty(t, confirmed, "Expect that event will not be confirmed")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)
		writerMock.AssertNumberOfCalls(t, "WriteMessages", 0)

		assert.Contains(t, out.String(), expectedError.Error())
	})
}
