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
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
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
// to be what the writer of score-storage relies on (it releases the events whose SyncedAt is older than an hour): set, the same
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
			log:         logging.NewWithoutTime(&out),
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
				t, out.waitFor(`"msg":"checking score changes"`, 2, nil),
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
			out.Reset()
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
				log:         logging.NewWithoutTime(&out),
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
			assert.NotContains(t, out.String(), `"level":"ERROR"`)

			writerMock.AssertExpectations(t)
			writerMock.AssertNumberOfCalls(t, "WriteMessages", 0)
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

		// the write fails: the watermark stays, in memory and in the state file
		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(timeToBytes(lastRegDate), nil)

		writerMock := eventsMocks.NewWriterInterface(t)
		writerMock.On(
			"WriteMessages",
			matchScoreEventMessages(t, expectedEvent)...,
		).Return(expectedError)

		maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
		maxLessonIdSetter.On("Set", expectedEvent.LessonId).Times(2).Return(nil)

		updatedLessonsImporter := &UpdatedScoresImporter{
			log:         logging.NewWithoutTime(&out),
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
		fileStorageMock.AssertExpectations(t)
		fileStorageMock.AssertNotCalled(t, "Set", mock.Anything)
		assert.True(t, lastRegDate.Equal(updatedLessonsImporter.getLastRegDate()), "the watermark has moved")

		assert.Contains(t, out.String(), `{"level":"ERROR","msg":"score scan failed","error":"sql: Scan error`)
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
				log:         logging.NewWithoutTime(&out),
				db:          db,
				cache:       NewTimeCache(1),
				writer:      writerMock,
				storage:     fileStorageMock,
				currentYear: NewMockCurrentYearGetter(t, 2030),
				maxLessonId: maxLessonIdSetter,
			}

			assert.NoError(t, updatedScoresImporter.pullUpdatedScores(nil))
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
				fmt.Sprintf(`"records":%d,"events":%d,`, records, len(testCase.expected)),
			)
		})
	}
}

// scoreEventsWriter records the score events of every WriteMessages call, so that a test of several polls can check
// what each poll wrote. SyncedAt, the time of the read, is checked to be set and then cleared,
// as the expected events leave it zero.
type scoreEventsWriter struct {
	t      *testing.T
	writes [][]events.ScoreEvent
}

func (writer *scoreEventsWriter) WriteMessages(_ context.Context, messages ...kafka.Message) error {
	var written []events.ScoreEvent
	for _, message := range messages {
		var event events.ScoreEvent
		assert.Equal(writer.t, events.ScoreEventName, string(message.Key))
		assert.NoError(writer.t, json.Unmarshal(message.Value, &event))
		assert.False(writer.t, event.SyncedAt.IsZero(), "SyncedAt is not set")
		event.SyncedAt = time.Time{}
		written = append(written, event)
	}
	writer.writes = append(writer.writes, written)
	return nil
}

func (writer *scoreEventsWriter) Close() error {
	return nil
}

// TestPullUpdatedScoresHoldsCutGroups runs the polls of each case one by one and checks what each of them writes
// (see "Holding a cut group" in updatedScoresImporter.go).
func TestPullUpdatedScoresHoldsCutGroups(t *testing.T) {
	now := time.Now()
	lastRegDate := time.Date(
		now.Year(), now.Month(), now.Day(),
		now.Hour(), now.Minute(), now.Second(),
		0, now.Location(),
	).Add(-time.Minute * 20)

	group := func(studentId uint, lessonId uint, parts ...events.ScorePart) events.ScoreEvent {
		return events.ScoreEvent{
			ScoreHeader: events.ScoreHeader{
				StudentId: studentId, LessonId: lessonId, DisciplineId: 110,
				Year: 2030, Semester: 2, ScoreSource: events.Realtime,
			},
			Parts: parts,
		}
	}
	half := func(id uint, lessonPart uint8, value float32, updatedAfter time.Duration) events.ScorePart {
		return events.ScorePart{
			Id: id, LessonPart: lessonPart, ScoreValue: events.ScoreValue{Value: value},
			UpdatedAt: lastRegDate.Add(updatedAfter),
		}
	}
	// scoreEdit is an edit event of the lesson that says, by previousScores, which halves the save changed.
	// A custom group event has no discipline.
	scoreEdit := func(lessonId string, disciplineId string, previousScores map[int]map[uint8]string) dekanatevents.ScoreEditEvent {
		return dekanatevents.ScoreEditEvent{
			CommonEventData: dekanatevents.CommonEventData{
				Timestamp: lastRegDate.Unix(), HasChanges: true,
				LessonId: lessonId, DisciplineId: disciplineId, Semester: "1",
			},
			PreviousScores: previousScores,
		}
	}
	bothHalvesOfStudent10 := map[int]map[uint8]string{10: {1: "", 2: "4"}}
	customGroupLesson := sql.NullInt32{Int32: 515410, Valid: true}

	type poll struct {
		// ageExpectations makes the kept expectations, and the record of the holds, older by this before the poll
		ageExpectations time.Duration
		// soon makes the poll start right after the one before it. Otherwise it starts minScoreGroupHoldTime later,
		// as the polls of Execute are a poll interval apart.
		soon  bool
		queue []dekanatevents.ScoreEditEvent
		// rows are the rows that the poll reads, as the groups they make
		rows []events.ScoreEvent
		// written is what the poll writes to Kafka, nothing if empty
		written []events.ScoreEvent
	}

	testCases := []struct {
		name string
		// the custom group lesson of every row, if any
		customGroupLessonId sql.NullInt32
		polls               []poll
		// how the holds of the case end
		completed, released uint64
	}{
		{
			name: "a cut group is held and completed by the next poll",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows:  []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
				{
					rows: []events.ScoreEvent{group(10, 130, half(502, 2, 4, time.Second+time.Millisecond*20))},
					written: []events.ScoreEvent{
						group(10, 130, half(501, 1, 3, time.Second), half(502, 2, 4, time.Second+time.Millisecond*20)),
					},
				},
			},
			completed: 1,
		},
		{
			name: "a hold is released by the next poll when the other half does not come, and only then",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows: []events.ScoreEvent{
						group(10, 130, half(501, 1, 3, time.Second)),
						group(11, 130, half(503, 1, 5, time.Second), half(504, 2, 5, time.Second)),
					},
					written: []events.ScoreEvent{
						group(11, 130, half(503, 1, 5, time.Second), half(504, 2, 5, time.Second)),
					},
				},
				{
					// this poll holds a group of its own: it releases only the group of the poll before
					queue: []dekanatevents.ScoreEditEvent{
						scoreEdit("131", "110", map[int]map[uint8]string{12: {1: "", 2: ""}}),
					},
					rows:    []events.ScoreEvent{group(12, 131, half(505, 2, 1, time.Second*2))},
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
				{
					written: []events.ScoreEvent{group(12, 131, half(505, 2, 1, time.Second*2))},
				},
			},
			released: 2,
		},
		{
			name: "the halves read later win over the held ones",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows:  []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
				{
					// the held half was written again, before the other one
					rows: []events.ScoreEvent{
						group(10, 130, half(501, 1, 5, time.Second*2), half(502, 2, 4, time.Second*2+time.Millisecond*20)),
					},
					written: []events.ScoreEvent{
						group(10, 130, half(501, 1, 5, time.Second*2), half(502, 2, 4, time.Second*2+time.Millisecond*20)),
					},
				},
			},
			completed: 1,
		},
		{
			name: "a poll that starts sooner than minScoreGroupHoldTime after the hold keeps holding",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows:  []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
				{
					// the forced poll on the tick of the regular one: it reads the held half again, but not the other one
					soon: true,
					rows: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
				{
					soon: true,
				},
				{
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
			},
			released: 1,
		},
		{
			name: "a (student, lesson) is held once per scoreChangeExpectationTTL",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows:  []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
				{
					rows: []events.ScoreEvent{group(20, 140, half(601, 1, 2, time.Second*3))},
					written: []events.ScoreEvent{
						group(20, 140, half(601, 1, 2, time.Second*3)),
						group(10, 130, half(501, 1, 3, time.Second)),
					},
				},
				{
					// the other half came too late for its group, and the event still expects it
					rows:    []events.ScoreEvent{group(10, 130, half(502, 2, 4, time.Second*4))},
					written: []events.ScoreEvent{group(10, 130, half(502, 2, 4, time.Second*4))},
				},
				{
					// a save after the TTL is held again
					ageExpectations: scoreChangeExpectationTTL,
					queue:           []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows:            []events.ScoreEvent{group(10, 130, half(503, 1, 5, time.Second*15))},
				},
				{
					written: []events.ScoreEvent{group(10, 130, half(503, 1, 5, time.Second*15))},
				},
			},
			released: 2,
		},
		{
			name: "the next poll reads the held half again, with the other half",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows:  []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
				{
					rows: []events.ScoreEvent{
						group(10, 130, half(501, 1, 3, time.Millisecond*1500), half(502, 2, 4, time.Millisecond*1520)),
					},
					written: []events.ScoreEvent{
						group(10, 130, half(501, 1, 3, time.Millisecond*1500), half(502, 2, 4, time.Millisecond*1520)),
					},
				},
			},
			completed: 1,
		},
		{
			name: "the next poll reads the held half again, alone: the hold ends, and the row read again is not held again",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows:  []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
				{
					rows:    []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
				{
					rows:    []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
			},
			released: 1,
		},
		{
			name: "no hold of a row read again, even when the event comes after the row",
			polls: []poll{
				{
					rows:    []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
				{
					queue:   []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows:    []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Millisecond*1500))},
				},
			},
		},
		{
			name: "no hold when the events do not say what changed, or say that nothing did",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{
						scoreEdit("130", "110", nil),
						scoreEdit("130", "110", map[int]map[uint8]string{}),
					},
					rows:    []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
			},
		},
		{
			name: "no hold when the other half did not change",
			polls: []poll{
				{
					// the half 2 of another student, or of another lesson, is not the other half
					queue: []dekanatevents.ScoreEditEvent{
						scoreEdit("130", "110", map[int]map[uint8]string{10: {1: ""}, 11: {2: ""}}),
						scoreEdit("131", "110", bothHalvesOfStudent10),
					},
					rows:    []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
			},
		},
		{
			name: "no hold when the group has both halves",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
					rows: []events.ScoreEvent{
						group(10, 130, half(501, 1, 3, time.Second), half(502, 2, 4, time.Second)),
					},
					written: []events.ScoreEvent{
						group(10, 130, half(501, 1, 3, time.Second), half(502, 2, 4, time.Second)),
					},
				},
			},
		},
		{
			name:                "a custom group event names the lesson by CUSTOM_GROUP_LESSON_ID",
			customGroupLessonId: customGroupLesson,
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("515410", "-1", bothHalvesOfStudent10)},
					rows:  []events.ScoreEvent{group(10, 450, half(502, 2, 4, time.Second))},
				},
				{
					// the held half 2 goes after the half 1 that completes it
					rows: []events.ScoreEvent{group(10, 450, half(501, 1, 3, time.Second+time.Millisecond*20))},
					written: []events.ScoreEvent{
						group(10, 450, half(501, 1, 3, time.Second+time.Millisecond*20), half(502, 2, 4, time.Second)),
					},
				},
			},
			completed: 1,
		},
		{
			name:                "no hold when a custom group event names the LESSON_ID, or a regular group event the CUSTOM_GROUP_LESSON_ID",
			customGroupLessonId: customGroupLesson,
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{
						scoreEdit("450", "-1", bothHalvesOfStudent10),
						scoreEdit("515410", "110", bothHalvesOfStudent10),
					},
					rows:    []events.ScoreEvent{group(10, 450, half(501, 1, 3, time.Second))},
					written: []events.ScoreEvent{group(10, 450, half(501, 1, 3, time.Second))},
				},
			},
		},
		{
			name: "no hold of a regular group lesson by a custom group event",
			polls: []poll{
				{
					queue:   []dekanatevents.ScoreEditEvent{scoreEdit("130", "-1", bothHalvesOfStudent10)},
					rows:    []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
					written: []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
			},
		},
		{
			name: "an expectation is kept after its event left the queue",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
				},
				{
					ageExpectations: scoreChangeExpectationTTL - time.Second,
					rows:            []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
				{
					rows: []events.ScoreEvent{group(10, 130, half(502, 2, 4, time.Second+time.Millisecond*20))},
					written: []events.ScoreEvent{
						group(10, 130, half(501, 1, 3, time.Second), half(502, 2, 4, time.Second+time.Millisecond*20)),
					},
				},
			},
			completed: 1,
		},
		{
			name: "an expectation is forgotten after scoreChangeExpectationTTL",
			polls: []poll{
				{
					queue: []dekanatevents.ScoreEditEvent{scoreEdit("130", "110", bothHalvesOfStudent10)},
				},
				{
					ageExpectations: scoreChangeExpectationTTL,
					rows:            []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
					written:         []events.ScoreEvent{group(10, 130, half(501, 1, 3, time.Second))},
				},
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var out bytes.Buffer

			db, dbMock, _ := sqlmock.New()
			fileStorageMock := fileStorageMocks.NewInterface(t)
			writer := &scoreEventsWriter{t: t}

			// every row read reports its lesson id, held or not
			maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
			lessonRecords := map[uint]int{}
			for _, poll := range testCase.polls {
				for _, event := range poll.rows {
					lessonRecords[event.LessonId] += len(event.Parts)
				}
			}
			for lessonId, count := range lessonRecords {
				maxLessonIdSetter.On("Set", lessonId).Times(count).Return(nil)
			}

			updatedScoresImporter := &UpdatedScoresImporter{
				log:         logging.NewWithoutTime(&out),
				db:          db,
				cache:       NewTimeCache(1),
				writer:      writer,
				storage:     fileStorageMock,
				currentYear: NewMockCurrentYearGetter(t, 2030),
				maxLessonId: maxLessonIdSetter,
				lastRegDate: lastRegDate,
			}
			completed, released := heldScoreGroupsCompletedTotal.Get(), heldScoreGroupsReleasedTotal.Get()

			for i, poll := range testCase.polls {
				// The bookkeeping follows every row read, held or not: the watermark is the newest REGDATE,
				// and the timestamp of a lesson is the newest REGDATE of its rows.
				watermark := updatedScoresImporter.lastRegDate
				lessonUpdatedAt := map[uint]time.Time{}
				for _, event := range poll.rows {
					for _, part := range event.Parts {
						if part.UpdatedAt.After(watermark) {
							watermark = part.UpdatedAt
						}
						if part.UpdatedAt.After(lessonUpdatedAt[event.LessonId]) {
							lessonUpdatedAt[event.LessonId] = part.UpdatedAt
						}
					}
				}
				if !watermark.Equal(updatedScoresImporter.lastRegDate) {
					fileStorageMock.On("Set", timeToBytes(watermark)).Once().Return(nil)
				}

				dbMock.ExpectBegin()
				dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).
					WithArgs(updatedScoresImporter.lastRegDate.Format(FirebirdTimeFormat)).
					WillReturnRows(scoreEventRows(testCase.customGroupLessonId, poll.rows...))
				dbMock.ExpectRollback()

				for j := range updatedScoresImporter.expectations {
					updatedScoresImporter.expectations[j].polledAt = updatedScoresImporter.expectations[j].polledAt.Add(-poll.ageExpectations)
				}
				for key, heldAt := range updatedScoresImporter.recentlyHeld {
					updatedScoresImporter.recentlyHeld[key] = heldAt.Add(-poll.ageExpectations)
				}
				if !poll.soon {
					for key, held := range updatedScoresImporter.heldGroups {
						held.heldAt = held.heldAt.Add(-minScoreGroupHoldTime)
						updatedScoresImporter.heldGroups[key] = held
					}
				}
				writer.writes = nil

				assert.NoError(t, updatedScoresImporter.pullUpdatedScores(poll.queue))

				if len(poll.written) == 0 {
					assert.Emptyf(t, writer.writes, "poll %d must write nothing", i+1)
				} else {
					assert.Equalf(t, [][]events.ScoreEvent{poll.written}, writer.writes, "poll %d", i+1)
				}
				assert.Truef(
					t, watermark.Equal(updatedScoresImporter.lastRegDate),
					"poll %d: the watermark is %s, not %s", i+1, updatedScoresImporter.lastRegDate, watermark,
				)
				for lessonId, updatedAt := range lessonUpdatedAt {
					assert.Equalf(t, updatedAt.Unix(), updatedScoresImporter.cache.Get(lessonId, false), "poll %d", i+1)
					if testCase.customGroupLessonId.Valid {
						assert.Equalf(
							t, updatedAt.Unix(),
							updatedScoresImporter.cache.Get(uint(testCase.customGroupLessonId.Int32), true), "poll %d", i+1,
						)
					}
				}
			}

			assert.NoError(t, dbMock.ExpectationsWereMet())
			assert.Empty(t, updatedScoresImporter.heldGroups, "the last poll of each case holds nothing")
			assert.Equal(t, completed+testCase.completed, heldScoreGroupsCompletedTotal.Get(), "completed holds")
			assert.Equal(t, released+testCase.released, heldScoreGroupsReleasedTotal.Get(), "released holds")
		})
	}
}

// newHoldingImporter returns an importer that reads the score rows of the given polls from the watermark lastRegDate,
// with no check of the watermark and the lesson ids, which TestPullUpdatedScoresHoldsCutGroups checks.
func newHoldingImporter(t *testing.T, lastRegDate time.Time) (*UpdatedScoresImporter, sqlmock.Sqlmock, *scoreEventsWriter) {
	db, dbMock, _ := sqlmock.New()
	fileStorageMock := fileStorageMocks.NewInterface(t)
	fileStorageMock.On("Set", mock.Anything).Maybe().Return(nil)
	maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
	maxLessonIdSetter.On("Set", mock.Anything).Maybe().Return(nil)
	writer := &scoreEventsWriter{t: t}

	return &UpdatedScoresImporter{
		log:         logging.NewWithoutTime(&bytes.Buffer{}),
		db:          db,
		cache:       NewTimeCache(1),
		writer:      writer,
		storage:     fileStorageMock,
		currentYear: NewMockCurrentYearGetter(t, 2030),
		maxLessonId: maxLessonIdSetter,
		lastRegDate: lastRegDate,
	}, dbMock, writer
}

func expectScoreRowsPoll(dbMock sqlmock.Sqlmock, rows *sqlmock.Rows) {
	dbMock.ExpectBegin()
	dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).WillReturnRows(rows)
	dbMock.ExpectRollback()
}

func TestPullUpdatedScoresHoldEdgeCases(t *testing.T) {
	lastRegDate := time.Now().Truncate(time.Second).Add(-time.Minute * 20)
	header := events.ScoreHeader{
		StudentId: 10, LessonId: 450, DisciplineId: 110,
		Year: 2030, Semester: 2, ScoreSource: events.Realtime,
	}
	firstHalf := events.ScorePart{
		Id: 501, LessonPart: 1, ScoreValue: events.ScoreValue{Value: 3}, UpdatedAt: lastRegDate.Add(time.Second),
	}
	bothHalvesOf := func(lessonId string, disciplineId string) dekanatevents.ScoreEditEvent {
		return dekanatevents.ScoreEditEvent{
			CommonEventData: dekanatevents.CommonEventData{
				Timestamp: lastRegDate.Unix(), HasChanges: true,
				LessonId: lessonId, DisciplineId: disciplineId, Semester: "1",
			},
			PreviousScores: map[int]map[uint8]string{10: {1: "", 2: ""}},
		}
	}
	ageHolds := func(importer *UpdatedScoresImporter) {
		for key, held := range importer.heldGroups {
			held.heldAt = held.heldAt.Add(-minScoreGroupHoldTime)
			importer.heldGroups[key] = held
		}
	}

	t.Run("a group is matched by the custom group lesson of its own rows, not of the next row", func(t *testing.T) {
		for _, testCase := range []struct {
			name                string
			event               dekanatevents.ScoreEditEvent
			groupCustomGroup    sql.NullInt32
			nextRowCustomGroup  sql.NullInt32
			expectGroupHeld     bool
			expectWrittenEvents int
		}{
			{
				name:                "custom group lesson, then a regular one",
				event:               bothHalvesOf("515410", "-1"),
				groupCustomGroup:    sql.NullInt32{Int32: 515410, Valid: true},
				expectGroupHeld:     true,
				expectWrittenEvents: 1,
			},
			{
				name:                "regular lesson, then a custom group one",
				event:               bothHalvesOf("515410", "-1"),
				nextRowCustomGroup:  sql.NullInt32{Int32: 515410, Valid: true},
				expectWrittenEvents: 2,
			},
		} {
			t.Run(testCase.name, func(t *testing.T) {
				importer, dbMock, writer := newHoldingImporter(t, lastRegDate)
				rows := sqlmock.NewRows(scoreSelectExpectedColumns).
					AddRow(
						firstHalf.Id, header.StudentId, header.LessonId, firstHalf.LessonPart, testCase.groupCustomGroup,
						header.DisciplineId, header.Semester, firstHalf.Value, false, firstHalf.UpdatedAt, false,
					).
					AddRow(
						601, 11, 130, 1, testCase.nextRowCustomGroup,
						header.DisciplineId, header.Semester, 5, false, firstHalf.UpdatedAt, false,
					)
				expectScoreRowsPoll(dbMock, rows)

				assert.NoError(t, importer.pullUpdatedScores([]dekanatevents.ScoreEditEvent{testCase.event}))
				assert.Equal(t, testCase.expectGroupHeld, len(importer.heldGroups) == 1)
				if assert.Len(t, writer.writes, 1) {
					assert.Len(t, writer.writes[0], testCase.expectWrittenEvents)
				}
				assert.NoError(t, dbMock.ExpectationsWereMet())
			})
		}
	})

	t.Run("a held group survives a failed poll", func(t *testing.T) {
		importer, dbMock, writer := newHoldingImporter(t, lastRegDate)
		heldGroup := events.ScoreEvent{ScoreHeader: header, Parts: []events.ScorePart{firstHalf}}
		expectScoreRowsPoll(dbMock, scoreEventRows(sql.NullInt32{}, heldGroup))
		assert.NoError(t, importer.pullUpdatedScores([]dekanatevents.ScoreEditEvent{bothHalvesOf("450", "110")}))
		assert.Len(t, importer.heldGroups, 1)

		dbMock.ExpectBegin()
		dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).WillReturnError(errors.New("connection lost"))
		dbMock.ExpectRollback()
		ageHolds(importer)
		assert.Error(t, importer.pullUpdatedScores(nil))
		assert.Len(t, importer.heldGroups, 1, "the failed poll keeps the held group")
		assert.Empty(t, writer.writes)

		expectScoreRowsPoll(dbMock, scoreEventRows(sql.NullInt32{}))
		assert.NoError(t, importer.pullUpdatedScores(nil))
		assert.Equal(t, [][]events.ScoreEvent{{heldGroup}}, writer.writes, "the next poll releases it")
		assert.Empty(t, importer.heldGroups)
		assert.NoError(t, dbMock.ExpectationsWereMet())
	})
}

// Execute polls on the next tick while a group is held, without waiting for a new event or for the forced poll.
// The poll after the hold reads the other half, and the hold has already confirmed the event.
func TestExecuteImportUpdatedScoresPollsWhileGroupHeld(t *testing.T) {
	var out syncBuffer
	now := time.Now()
	lastRegDate := time.Date(
		now.Year(), now.Month(), now.Day(),
		now.Hour(), now.Minute(), now.Second(),
		0, now.Location(),
	).Add(-time.Minute * 20)

	header := events.ScoreHeader{
		StudentId: 10, LessonId: 130, DisciplineId: 110,
		Year: 2030, Semester: 2, ScoreSource: events.Realtime,
	}
	firstHalf := events.ScorePart{
		Id: 501, LessonPart: 1, ScoreValue: events.ScoreValue{Value: 3}, UpdatedAt: lastRegDate.Add(time.Second),
	}
	secondHalf := events.ScorePart{
		Id: 502, LessonPart: 2, ScoreValue: events.ScoreValue{Value: 4},
		UpdatedAt: lastRegDate.Add(time.Second + time.Millisecond*20),
	}

	scoreEditEvent := dekanatevents.ScoreEditEvent{
		CommonEventData: dekanatevents.CommonEventData{
			Timestamp: firstHalf.UpdatedAt.Unix(), HasChanges: true,
			LessonId: "130", DisciplineId: "110", Semester: "1",
		},
		PreviousScores: map[int]map[uint8]string{10: {1: "", 2: ""}},
	}

	db, dbMock, _ := sqlmock.New()
	dbMock.MatchExpectationsInOrder(true)
	dbMock.ExpectBegin()
	dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).
		WithArgs(lastRegDate.Format(FirebirdTimeFormat)).
		WillReturnRows(scoreEventRows(sql.NullInt32{}, events.ScoreEvent{ScoreHeader: header, Parts: []events.ScorePart{firstHalf}}))
	dbMock.ExpectRollback()
	dbMock.ExpectBegin()
	dbMock.ExpectQuery(regexp.QuoteMeta(UpdateScoreQuery)).
		WithArgs(firstHalf.UpdatedAt.Format(FirebirdTimeFormat)).
		WillReturnRows(scoreEventRows(sql.NullInt32{}, events.ScoreEvent{ScoreHeader: header, Parts: []events.ScorePart{secondHalf}}))
	dbMock.ExpectRollback()

	fileStorageMock := fileStorageMocks.NewInterface(t)
	fileStorageMock.On("Set", timeToBytes(firstHalf.UpdatedAt)).Once().Return(nil)
	fileStorageMock.On("Set", timeToBytes(secondHalf.UpdatedAt)).Once().Return(nil)

	// AddEvent and the two rows
	maxLessonIdSetter := mocks.NewMaxLessonIdSetterInterface(t)
	maxLessonIdSetter.On("Set", header.LessonId).Times(3).Return(nil)

	writer := &scoreEventsWriter{t: t}
	updatedScoresImporter := &UpdatedScoresImporter{
		log:         logging.NewWithoutTime(&out),
		db:          db,
		cache:       NewTimeCache(1),
		writer:      writer,
		storage:     fileStorageMock,
		currentYear: NewMockCurrentYearGetter(t, header.Year),
		maxLessonId: maxLessonIdSetter,
		lastRegDate: lastRegDate,
	}
	updatedScoresImporter.AddEvent(scoreEditEvent)

	// Execute starts its forced poll ticker after this timer, so the timer fires first.
	forcedPollDue := make(chan struct{})
	defer time.AfterFunc(defaultForcePollInterval, func() { close(forcedPollDue) }).Stop()
	confirmed := runExecute(updatedScoresImporter.Execute, updatedScoresImporter.GetConfirmed(), func() {
		assert.True(
			t, out.waitFor(`"msg":"checking score changes"`, 2, forcedPollDue),
			"Expect the poll after the hold on the next tick, before the forced poll",
		)
		assert.True(t, out.waitFor(`"msg":"import finished"`, 2, nil))
	})

	assert.Equal(t, []dekanatevents.ScoreEditEvent{scoreEditEvent}, confirmed, "Expect the event confirmed by the held row")
	assert.Equal(
		t, [][]events.ScoreEvent{{{ScoreHeader: header, Parts: []events.ScorePart{firstHalf, secondHalf}}}}, writer.writes,
		"Expect one message with both halves",
	)
	assert.NoError(t, dbMock.ExpectationsWereMet())
	assert.Contains(t, out.String(), `"records":1,"events":0,"held_groups":1}`)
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
			log:         logging.NewWithoutTime(&out),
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
		writerMock.AssertNumberOfCalls(t, "WriteMessages", 0)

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
			log:     logging.NewWithoutTime(&out),
			storage: fileStorageMock,
		}

		mixExpectedLastRegDate := time.Now().Add(-time.Minute * 1)
		actualLastRegDate := updatedLessonsImporter.getLastRegDate()

		assert.True(t, actualLastRegDate.After(mixExpectedLastRegDate))
		assert.Contains(t, out.String(), `{"level":"ERROR","msg":"last reg date read failed","error":"`+expectedError.Error()+`"}`)
	})

	t.Run("Get last reg date - too old datetime", func(t *testing.T) {
		out.Reset()

		fileStorageMock := fileStorageMocks.NewInterface(t)
		fileStorageMock.On("Get").Once().Return(timeToBytes(time.Now().Add(-time.Hour*7)), nil)

		updatedLessonsImporter := &UpdatedScoresImporter{
			log:     logging.NewWithoutTime(&out),
			storage: fileStorageMock,
		}

		mixExpectedLastRegDate := time.Now().Add(-time.Hour * 6)
		actualLastRegDate := updatedLessonsImporter.getLastRegDate()

		assert.True(t, actualLastRegDate.After(mixExpectedLastRegDate))
		assert.Contains(t, out.String(), `{"level":"WARN","msg":"last reg date older than 6 hours, set to 6 hours ago","last_reg_date":"`)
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
			log:     logging.NewWithoutTime(&out),
			storage: fileStorageMock,
		}

		actualError := updatedLessonsImporter.setLastRegDate(newLastRegDate)

		assert.Error(t, actualError)
		assert.Equal(t, expectedError, actualError)

		assert.Contains(t, out.String(), `{"level":"ERROR","msg":"last reg date write failed","error":"`+expectedError.Error()+`"}`)
	})
}
