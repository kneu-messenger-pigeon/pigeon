package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/services/realtime-importer/mocks"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	eventsMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	fileStorageMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/filestorage/mocks"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

var scoreSelectExpectedColumns = []string{
	"ID", "STUDENT_ID", "LESSON_ID", "LESSON_PART",
	"CUSTOM_GROUP_LESSON_ID", // custom group lesson id
	"DISCIPLINE_ID", "SEMESTER",
	"SCORE", "IS_ABSENT", "REGDATE", "IS_DELETED",
}

// scoreEventRows returns the T_EV_9 rows that ScoreSelect reads for the given events: one row per half,
// in the order of the events and their parts, the order ScoreSelectOrderBy gives.
func scoreEventRows(customGroupLessonId sql.NullInt32, scoreEvents ...events.ScoreEvent) *sqlmock.Rows {
	rows := sqlmock.NewRows(scoreSelectExpectedColumns)
	for _, event := range scoreEvents {
		for _, part := range event.Parts {
			rows.AddRow(
				part.Id, event.StudentId, event.LessonId, part.LessonPart,
				customGroupLessonId,
				event.DisciplineId, event.Semester, part.Value, part.IsAbsent,
				part.UpdatedAt, part.IsDeleted,
			)
		}
	}
	return rows
}

// matchScoreEventMessages returns the WriteMessages arguments that match one message per expected event, in order.
//
// SyncedAt is the time of the read, unknown to the test, so the expected events leave it zero. It is checked instead
// to be what storage-writer relies on (it releases the events whose SyncedAt is older than an hour): set, the same
// for every message of the call, and taken by the read under test, so not before the mocks were set up
// (when this is called) and not after WriteMessages was called. The rest of the event is compared exactly.
func matchScoreEventMessages(t *testing.T, expected ...events.ScoreEvent) []any {
	notBefore := time.Now()
	// testify matches the arguments of a call in order, so the first message sets the SyncedAt of the call
	var callSyncedAt time.Time
	arguments := []any{mock.MatchedBy(func(ctx context.Context) bool { return true })}
	for i, expectedEvent := range expected {
		arguments = append(arguments, mock.MatchedBy(func(message kafka.Message) bool {
			var actualEvent events.ScoreEvent
			_ = json.Unmarshal(message.Value, &actualEvent)
			syncedAt := actualEvent.SyncedAt
			actualEvent.SyncedAt = time.Time{}
			if i == 0 {
				callSyncedAt = syncedAt
			}

			return assert.Equal(t, events.ScoreEventName, string(message.Key)) &&
				assert.False(t, syncedAt.IsZero(), "SyncedAt is not set") &&
				assert.Truef(t, syncedAt.Equal(callSyncedAt), "SyncedAt %s differs from %s of the first message", syncedAt, callSyncedAt) &&
				assert.Falsef(t, syncedAt.Before(notBefore), "SyncedAt %s is before the mocks were set up at %s", syncedAt, notBefore) &&
				assert.Falsef(t, syncedAt.After(time.Now()), "SyncedAt %s is after WriteMessages was called", syncedAt) &&
				assert.Equalf(t, expectedEvent, actualEvent, "Unexpected event: %v \n", actualEvent)
		}))
	}
	return arguments
}

func timeToBytes(t time.Time) []byte {
	b, _ := t.MarshalBinary()
	return b
}

func TestExecuteImportUpdatedScores(t *testing.T) {
	var out syncBuffer
	var expectedEvent events.ScoreEvent

	lastRegDate := time.Now().Add(-time.Minute * 20)
	lastRegDate = lastRegDate.Add(-time.Duration(lastRegDate.Nanosecond()))

	lastRegDate = time.Date(
		lastRegDate.Year(), lastRegDate.Month(), lastRegDate.Day(),
		lastRegDate.Hour(), lastRegDate.Minute(), lastRegDate.Second(),
		0, lastRegDate.Location(),
	)

	syncedAtRewrite := time.Now()
	syncedAtRewrite = time.Date(
		syncedAtRewrite.Year(), syncedAtRewrite.Month(), syncedAtRewrite.Day(),
		syncedAtRewrite.Hour(), syncedAtRewrite.Minute(), syncedAtRewrite.Second(),
		0, syncedAtRewrite.Location(),
	)

	testScoreUpdated := func(t *testing.T, lessonId int, customGroupLessonId int) {
		out.Reset()
		expectedEvent = events.ScoreEvent{
			ScoreHeader: events.ScoreHeader{
				LessonId:     uint(lessonId),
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
					IsDeleted: true,
				},
				UpdatedAt: syncedAtRewrite,
			}},
		}

		updatedScoreEvent := dekanatevents.ScoreEditEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				Timestamp:     time.Now().Unix(),
				Semester:      strconv.Itoa(int(expectedEvent.Semester)),
			},
		}

		if customGroupLessonId != 0 {
			updatedScoreEvent.LessonId = strconv.Itoa(customGroupLessonId)
			updatedScoreEvent.DisciplineId = "-1"
		} else {
			updatedScoreEvent.LessonId = strconv.Itoa(lessonId)
			updatedScoreEvent.DisciplineId = strconv.Itoa(int(expectedEvent.DisciplineId))
		}

		customGroupLessonIdSql := sql.NullInt32{
			Int32: int32(customGroupLessonId),
			Valid: customGroupLessonId != 0,
		}

		rows := scoreEventRows(customGroupLessonIdSql, expectedEvent)

		db, dbMock, _ := sqlmock.New()
		dbMock.MatchExpectationsInOrder(true)

		dbMock.ExpectBegin()

		dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).
			WithArgs(sqlmock.AnyArg()).
			WillReturnRows(rows)

		dbMock.ExpectRollback()

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Times(1).Return(nil, nil)
		fileStorageMock.On("Set", timeToBytes(expectedEvent.Parts[0].UpdatedAt)).Once().Return(nil)

		writerMock := eventsMocks.NewWriterInterface(t)
		writerMock.On(
			"WriteMessages",
			matchScoreEventMessages(t, expectedEvent)...,
		).Return(nil)

		maxLessonIdSetterTimes := 1
		if customGroupLessonId == 0 {
			maxLessonIdSetterTimes = 2
		}

		maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
		maxLessonIdSetter.On("Set", uint(lessonId)).
			Times(maxLessonIdSetterTimes).
			Return(nil)

		updatedLessonsImporter := &UpdatedScoresImporter{
			out:         &out,
			db:          db,
			cache:       NewTimeCache(1),
			writer:      writerMock,
			storage:     fileStorageMock,
			currentYear: NewMockCurrentYearGetter(t, expectedEvent.Year),
			maxLessonId: maxLessonIdSetter,
		}

		updatedLessonsImporter.AddEvent(updatedScoreEvent)

		if customGroupLessonId == 0 {
			maxLessonIdSetter.AssertCalled(t, "Set", expectedEvent.LessonId)
		} else {
			maxLessonIdSetter.AssertNotCalled(t, "Set", expectedEvent.LessonId)
		}

		confirmed := runExecute(updatedLessonsImporter.Execute, updatedLessonsImporter.GetConfirmed(), func() {
			// the first poll confirms the event; keep running until the forced poll after defaultForcePollInterval
			assert.True(
				t, out.waitFor("Check new scores changes after", 2, nil),
				"Expect forced poll after defaultForcePollInterval",
			)
		})

		assert.Equalf(t, []dekanatevents.ScoreEditEvent{updatedScoreEvent}, confirmed, "Expect that event will be confirmed")
		assert.NoError(t, dbMock.ExpectationsWereMet())

		writerMock.AssertExpectations(t)
		fileStorageMock.AssertExpectations(t)
	}

	t.Run("Score updated - regular group", func(t *testing.T) {
		testScoreUpdated(t, 130, 0)
	})

	t.Run("Score updated - custom group", func(t *testing.T) {
		testScoreUpdated(t, 450, 515410)
	})

	t.Run("Score not created in DB", func(t *testing.T) {
		TestScoreNotCreated := func(t *testing.T, hasChanges bool) {
			expectedEvent = events.ScoreEvent{
				ScoreHeader: events.ScoreHeader{
					LessonId:     130,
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
						IsDeleted: false,
					},
				}},
			}

			updateScoreEvent := dekanatevents.ScoreEditEvent{
				CommonEventData: dekanatevents.CommonEventData{
					ReceiptHandle: nil,
					Timestamp:     time.Now().Unix(),
					HasChanges:    hasChanges,
					LessonId:      strconv.Itoa(int(expectedEvent.LessonId)),
					DisciplineId:  strconv.Itoa(int(expectedEvent.DisciplineId)),
					Semester:      strconv.Itoa(int(expectedEvent.Semester)),
				},
			}

			db, dbMock, _ := sqlmock.New()

			dbMock.ExpectBegin()
			dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).WithArgs(
				lastRegDate.Format(FirebirdTimeFormat),
			).WillReturnRows(
				sqlmock.NewRows(scoreSelectExpectedColumns),
			)
			dbMock.ExpectRollback()

			fileStorageMock := fileStorageMocks.NewInterface(t)
			fileStorageMock.On("Get").Once().Return(timeToBytes(lastRegDate), nil)

			writerMock := eventsMocks.NewWriterInterface(t)

			maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
			maxLessonIdSetter.On("Set", expectedEvent.LessonId).Once().Return(nil)

			updatedLessonsImporter := &UpdatedScoresImporter{
				out:         &out,
				db:          db,
				cache:       NewTimeCache(1),
				writer:      writerMock,
				storage:     fileStorageMock,
				maxLessonId: maxLessonIdSetter,
			}

			updatedLessonsImporter.AddEvent(updateScoreEvent)
			maxLessonIdSetter.AssertCalled(t, "Set", expectedEvent.LessonId)

			confirmed := executeOnce(updatedLessonsImporter.Execute, updatedLessonsImporter.GetConfirmed())

			if hasChanges {
				assert.Empty(t, confirmed, "Expect that event will not be confirmed - changes not found in DB")
			} else {
				assert.Equalf(t, []dekanatevents.ScoreEditEvent{updateScoreEvent}, confirmed, "Expect that event will be confirmed - no changes in DB os nothing to found and confirm")
			}

			err := dbMock.ExpectationsWereMet()
			assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)
			assert.NotContains(t, out.String(), "error", "output should not contain error message")

			writerMock.AssertExpectations(t)
			writerMock.AssertNotCalled(t, "WriteMessages")
			fileStorageMock.AssertExpectations(t)
		}

		t.Run("Score not created in DB - no changes", func(t *testing.T) {
			TestScoreNotCreated(t, false)
		})

		t.Run("Score not created in DB - has changes", func(t *testing.T) {
			TestScoreNotCreated(t, true)
		})
	})

	t.Run("Error rows and Error write to Kafka", func(t *testing.T) {
		out.Reset()
		expectedError := errors.New("expected error")

		expectedEvent = events.ScoreEvent{
			ScoreHeader: events.ScoreHeader{
				LessonId:     130,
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
					IsDeleted: false,
				},
				UpdatedAt: syncedAtRewrite.Add(-time.Minute),
			}},
		}

		updateScoreEvent := dekanatevents.ScoreEditEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				Timestamp:     time.Now().Unix(),
				HasChanges:    true,
				LessonId:      strconv.Itoa(int(expectedEvent.LessonId)),
				DisciplineId:  strconv.Itoa(int(expectedEvent.DisciplineId)),
				Semester:      strconv.Itoa(int(expectedEvent.Semester)),
			},
		}

		db, dbMock, _ := sqlmock.New()

		dbMock.ExpectBegin()
		dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).WithArgs(
			lastRegDate.Format(FirebirdTimeFormat),
		).WillReturnRows(
			scoreEventRows(sql.NullInt32{}, expectedEvent).AddRow(
				nil, expectedEvent.StudentId, expectedEvent.LessonId, false,
				sql.NullInt32{}, // custom group lesson id
				expectedEvent.DisciplineId, "", expectedEvent.Parts[0].Value, expectedEvent.Parts[0].IsAbsent,
				nil, expectedEvent.Parts[0].IsDeleted,
			),
		)
		dbMock.ExpectRollback()

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(timeToBytes(lastRegDate), nil)
		fileStorageMock.On(
			"Set", timeToBytes(expectedEvent.Parts[0].UpdatedAt),
		).Once().Return(nil)

		writerMock := eventsMocks.NewWriterInterface(t)
		writerMock.On(
			"WriteMessages",
			matchScoreEventMessages(t, expectedEvent)...,
		).Return(expectedError)

		maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
		maxLessonIdSetter.On("Set", expectedEvent.LessonId).Times(2).Return(nil)

		updatedLessonsImporter := &UpdatedScoresImporter{
			out:         &out,
			db:          db,
			cache:       NewTimeCache(1),
			writer:      writerMock,
			storage:     fileStorageMock,
			currentYear: NewMockCurrentYearGetter(t, expectedEvent.Year),
			maxLessonId: maxLessonIdSetter,
		}

		updatedLessonsImporter.AddEvent(updateScoreEvent)
		confirmed := executeOnce(updatedLessonsImporter.Execute, updatedLessonsImporter.GetConfirmed())

		assert.Empty(t, confirmed, "Expect that event will not be confirmed")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)

		assert.Contains(t, out.String(), "Error with fetching score: sql")
		assert.Contains(t, out.String(), expectedError.Error())
	})
}

func TestPullUpdatedScoresFoldsHalves(t *testing.T) {
	now := time.Now()
	lastRegDate := time.Date(
		now.Year(), now.Month(), now.Day(),
		now.Hour(), now.Minute(), now.Second(),
		0, now.Location(),
	).Add(-time.Minute * 20)

	header := func(studentId uint, lessonId uint) events.ScoreHeader {
		return events.ScoreHeader{
			StudentId: studentId, LessonId: lessonId, DisciplineId: 110,
			Year: 2030, Semester: 2, ScoreSource: events.Realtime,
		}
	}
	// REGDATE keeps fractions of a second, and the halves of one save are milliseconds apart
	half := func(id uint, lessonPart uint8, value float32, updatedAfter time.Duration) events.ScorePart {
		return events.ScorePart{
			Id: id, LessonPart: lessonPart, ScoreValue: events.ScoreValue{Value: value},
			UpdatedAt: lastRegDate.Add(updatedAfter),
		}
	}

	testCases := []struct {
		name     string
		expected []events.ScoreEvent
		// the custom group lesson id of every row, if any
		customGroupLessonId sql.NullInt32
	}{
		{
			name: "single half",
			expected: []events.ScoreEvent{
				{ScoreHeader: header(10, 130), Parts: []events.ScorePart{half(501, 2, 3, time.Second)}},
			},
		},
		{
			name: "both halves fold into one message",
			expected: []events.ScoreEvent{
				{ScoreHeader: header(10, 130), Parts: []events.ScorePart{
					half(501, 1, 3, time.Second), half(502, 2, 4, time.Second+time.Millisecond*22),
				}},
			},
		},
		{
			name: "adjacent lessons of one student",
			expected: []events.ScoreEvent{
				{ScoreHeader: header(10, 130), Parts: []events.ScorePart{
					half(501, 1, 3, time.Second*3), half(502, 2, 4, time.Second),
				}},
				{ScoreHeader: header(10, 131), Parts: []events.ScorePart{half(503, 1, 5, time.Second*2)}},
			},
		},
		{
			name: "adjacent students of one custom group lesson, the last group flushed with both halves",
			expected: []events.ScoreEvent{
				{ScoreHeader: header(10, 130), Parts: []events.ScorePart{half(501, 2, 3, time.Second*4)}},
				{ScoreHeader: header(11, 130), Parts: []events.ScorePart{
					half(504, 1, 2, time.Second), half(505, 2, 1, time.Second*2),
				}},
				{ScoreHeader: header(12, 130), Parts: []events.ScorePart{
					half(506, 1, 0, time.Second), half(507, 2, 5, time.Second),
				}},
			},
			customGroupLessonId: sql.NullInt32{Int32: 515410, Valid: true},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var out bytes.Buffer

			// the per-row bookkeeping the grouping must keep: the watermark is the max REGDATE of all rows,
			// the timestamp of a lesson is the newest REGDATE of its rows (not that of its last row: the rows are
			// ordered by student), and every row reports its lesson id
			records := 0
			nextLastRegDate := lastRegDate
			lessonUpdatedAt := map[uint]time.Time{}
			lessonRecords := map[uint]int{}
			for _, event := range testCase.expected {
				for _, part := range event.Parts {
					records++
					if part.UpdatedAt.After(nextLastRegDate) {
						nextLastRegDate = part.UpdatedAt
					}
					if part.UpdatedAt.After(lessonUpdatedAt[event.LessonId]) {
						lessonUpdatedAt[event.LessonId] = part.UpdatedAt
					}
					lessonRecords[event.LessonId]++
				}
			}

			db, dbMock, _ := sqlmock.New()
			dbMock.ExpectBegin()
			dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).
				WithArgs(lastRegDate.Format(FirebirdTimeFormat)).
				WillReturnRows(scoreEventRows(testCase.customGroupLessonId, testCase.expected...))
			dbMock.ExpectRollback()

			fileStorageMock := fileStorageMocks.NewInterface(t)
			fileStorageMock.On("Get").Once().Return(timeToBytes(lastRegDate), nil)
			fileStorageMock.On("Set", timeToBytes(nextLastRegDate)).Once().Return(nil)

			writerMock := eventsMocks.NewWriterInterface(t)
			writerMock.On(
				"WriteMessages",
				matchScoreEventMessages(t, testCase.expected...)...,
			).Once().Return(nil)

			maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
			for lessonId, count := range lessonRecords {
				maxLessonIdSetter.On("Set", lessonId).Times(count).Return(nil)
			}

			updatedScoresImporter := &UpdatedScoresImporter{
				out:         &out,
				db:          db,
				cache:       NewTimeCache(1),
				writer:      writerMock,
				storage:     fileStorageMock,
				currentYear: NewMockCurrentYearGetter(t, 2030),
				maxLessonId: maxLessonIdSetter,
			}

			assert.NoError(t, updatedScoresImporter.pullUpdatedScores())
			assert.NoError(t, dbMock.ExpectationsWereMet())
			for lessonId, updatedAt := range lessonUpdatedAt {
				assert.Equal(t, updatedAt.Unix(), updatedScoresImporter.cache.Get(lessonId, false))
				if testCase.customGroupLessonId.Valid {
					// the rows of the custom group lesson are those of its one lesson, so it has the same timestamp
					assert.Equal(
						t, updatedAt.Unix(),
						updatedScoresImporter.cache.Get(uint(testCase.customGroupLessonId.Int32), true),
					)
				}
			}
			assert.Contains(
				t, out.String(),
				fmt.Sprintf("get %d updated records in %d score events", records, len(testCase.expected)),
			)
		})
	}
}

func TestImportUpdatedScoresLesson(t *testing.T) {
	var out bytes.Buffer

	t.Run("Transaction Begin error", func(t *testing.T) {

		out.Reset()
		expectedError := errors.New("expected error")

		expectedEvent := events.ScoreEvent{
			ScoreHeader: events.ScoreHeader{
				LessonId:     130,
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
					IsDeleted: false,
				},
			}},
		}

		updateScoreEvent := dekanatevents.ScoreEditEvent{
			CommonEventData: dekanatevents.CommonEventData{
				ReceiptHandle: nil,
				HasChanges:    true,
				Timestamp:     time.Now().Unix(),
				LessonId:      strconv.Itoa(int(expectedEvent.LessonId)),
				DisciplineId:  strconv.Itoa(int(expectedEvent.DisciplineId)),
				Semester:      strconv.Itoa(int(expectedEvent.Semester)),
			},
		}

		db, dbMock, _ := sqlmock.New()
		dbMock.ExpectBegin().WillReturnError(expectedError)

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(nil, nil)

		writerMock := eventsMocks.NewWriterInterface(t)

		maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
		maxLessonIdSetter.On("Set", expectedEvent.LessonId).Once().Return(nil)

		updatedLessonsImporter := &UpdatedScoresImporter{
			out:         &out,
			db:          db,
			cache:       NewTimeCache(1),
			writer:      writerMock,
			storage:     fileStorageMock,
			maxLessonId: maxLessonIdSetter,
		}

		updatedLessonsImporter.AddEvent(updateScoreEvent)
		confirmed := executeOnce(updatedLessonsImporter.Execute, updatedLessonsImporter.GetConfirmed())

		assert.Empty(t, confirmed, "Expect that event will not be confirmed")

		err := dbMock.ExpectationsWereMet()
		assert.NoErrorf(t, err, "there were unfulfilled expectations: %s", err)

		writerMock.AssertExpectations(t)
		writerMock.AssertNotCalled(t, "WriteMessages")

		assert.Contains(t, out.String(), expectedError.Error())
	})
}

func TestGetLastRegDate(t *testing.T) {
	var out bytes.Buffer

	t.Run("Get last reg date - storage error", func(t *testing.T) {
		out.Reset()
		expectedError := errors.New("expected error")

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(nil, expectedError)

		updatedLessonsImporter := &UpdatedScoresImporter{
			out:     &out,
			storage: fileStorageMock,
		}

		mixExpectedLastRegDate := time.Now().Add(-time.Minute * 1)
		actualLastRegDate := updatedLessonsImporter.getLastRegDate()

		assert.True(t, actualLastRegDate.After(mixExpectedLastRegDate))
		assert.Contains(t, out.String(), "Failed to get score Last Rag Date from file "+expectedError.Error())
	})

	t.Run("Get last reg date - too old datetime", func(t *testing.T) {
		out.Reset()

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(timeToBytes(time.Now().Add(-time.Hour*7)), nil)

		updatedLessonsImporter := &UpdatedScoresImporter{
			out:     &out,
			storage: fileStorageMock,
		}

		mixExpectedLastRegDate := time.Now().Add(-time.Hour * 6)
		actualLastRegDate := updatedLessonsImporter.getLastRegDate()

		assert.True(t, actualLastRegDate.After(mixExpectedLastRegDate))
		assert.Contains(t, out.String(), "Last Reg Date is too old, set to 6 hours ago")
	})
}

func TestSetLastRegDate(t *testing.T) {
	var out bytes.Buffer

	t.Run("Set last reg date - storage error", func(t *testing.T) {
		out.Reset()
		expectedError := errors.New("expected error")

		now := time.Now()
		newLastRegDate := time.Date(
			now.Year(), now.Month(), now.Day(),
			now.Hour(), now.Minute(), now.Second(),
			0, now.Location(),
		).Add(-time.Minute * 10)

		var matchDatetimeContext = mock.MatchedBy(func(b []byte) bool {
			var v time.Time
			err := v.UnmarshalBinary(b)
			return assert.NoError(t, err) && assert.Equal(t, newLastRegDate, v)
		})

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Set", matchDatetimeContext).Once().Return(expectedError)

		updatedLessonsImporter := &UpdatedScoresImporter{
			out:     &out,
			storage: fileStorageMock,
		}

		actualError := updatedLessonsImporter.setLastRegDate(newLastRegDate)

		assert.Error(t, actualError)
		assert.Equal(t, expectedError, actualError)

		assert.Contains(t, out.String(), "Failed to write setLastRegDate "+expectedError.Error())
	})
}
