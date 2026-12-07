package writer

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redismock/v9"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"strconv"
	"testing"
	"time"
)

func TestWriteScore(t *testing.T) {
	ctx := context.Background()

	header := events.ScoreHeader{
		StudentId:    123,
		LessonId:     150,
		DisciplineId: 234,
		Year:         2028,
		Semester:     1,
		SyncedAt:     time.Date(2028, time.Month(11), 12, 14, 35, 13, 0, time.Local),
	}

	// the first half is saved later than the second one
	firstPartUpdatedAt := time.Date(2028, time.Month(11), 12, 14, 30, 45, 0, time.Local)
	secondPartUpdatedAt := time.Date(2028, time.Month(11), 12, 14, 30, 40, 0, time.Local)

	makePart := func(lessonPart uint8, value events.ScoreValue) events.ScorePart {
		part := events.ScorePart{
			Id:         112230 + uint(lessonPart),
			LessonPart: lessonPart,
			ScoreValue: value,
			UpdatedAt:  firstPartUpdatedAt,
		}
		if lessonPart == 2 {
			part.UpdatedAt = secondPartUpdatedAt
		}
		return part
	}

	studentDisciplineScoresKey := "2028:1:scores:123:234"
	firstLessonKey := "150:1"
	secondLessonKey := "150:2"

	disciplineTotalsKey := "2028:1:totals:234"
	studentDisciplinesKey := "2028:1:student_disciplines:123"

	disciplineSemesterUpdatedAtKey := "2028:discipline_semester_updated_at:234"
	firstPartUpdatedAtValue := "1" + strconv.Itoa(int(firstPartUpdatedAt.Unix()))
	secondPartUpdatedAtValue := "1" + strconv.Itoa(int(secondPartUpdatedAt.Unix()))

	absentValue := strconv.Itoa(int(IsAbsentScoreValue))

	// the ID of the outbox entry that the script added for the change
	outboxEntry := mock.MatchedBy(func(id string) bool { return id != "" })

	newScoreWriter := func(t *testing.T, redisClient redis.UniversalClient) (*ScoreWriter, *MockScoresChangesFeedWriterInterface) {
		scoresChangesFeedWriter := NewMockScoresChangesFeedWriterInterface(t)
		scoreWriter := &ScoreWriter{
			scoresChangesFeedWriter: scoresChangesFeedWriter,
		}
		scoreWriter.setRedis(redisClient)
		return scoreWriter, scoresChangesFeedWriter
	}

	// projection is what the writer keeps of one student's discipline in Redis
	type projection struct {
		scores map[string]string
		// total is nil when the student has no member in the discipline totals
		total       *float64
		updatedAt   string
		disciplines []string
	}

	total := func(value float64) *float64 {
		return &value
	}

	setProjection := func(t *testing.T, redisClient *redis.Client, stored projection) {
		if len(stored.scores) != 0 {
			assert.NoError(t, redisClient.HSet(ctx, studentDisciplineScoresKey, stored.scores).Err())
		}
		if stored.total != nil {
			assert.NoError(t, redisClient.ZAdd(ctx, disciplineTotalsKey, redis.Z{Score: *stored.total, Member: "123"}).Err())
		}
		if stored.updatedAt != "" {
			assert.NoError(t, redisClient.Set(ctx, disciplineSemesterUpdatedAtKey, stored.updatedAt, 0).Err())
		}
		for _, discipline := range stored.disciplines {
			assert.NoError(t, redisClient.SAdd(ctx, studentDisciplinesKey, discipline).Err())
		}
	}

	assertProjection := func(t *testing.T, redisClient *redis.Client, expected projection) {
		scores := redisClient.HGetAll(ctx, studentDisciplineScoresKey).Val()
		if expected.scores == nil {
			expected.scores = map[string]string{}
		}
		assert.Equal(t, expected.scores, scores)

		storedTotal, err := redisClient.ZScore(ctx, disciplineTotalsKey, "123").Result()
		if expected.total == nil {
			assert.ErrorIs(t, err, redis.Nil, "the student has no total")
		} else {
			assert.NoError(t, err)
			assert.Equal(t, *expected.total, storedTotal)
		}

		assert.Equal(t, expected.updatedAt, redisClient.Get(ctx, disciplineSemesterUpdatedAtKey).Val())

		disciplines := redisClient.SMembers(ctx, studentDisciplinesKey).Val()
		if expected.disciplines == nil {
			expected.disciplines = []string{}
		}
		assert.ElementsMatch(t, expected.disciplines, disciplines)
	}

	t.Run("general expectation score", func(t *testing.T) {
		scoreWriter := ScoreWriter{}

		assert.IsType(t, scoreWriter.getExpectedEventType(), &events.ScoreEvent{})
		assert.Equal(t, scoreWriter.getExpectedMessageKey(), events.ScoreEventName)
	})

	t.Run("event without parts is no-op", func(t *testing.T) {
		// a legacy one-half payload without LessonPart decodes into an event without parts
		var event events.ScoreEvent
		err := json.Unmarshal([]byte(`{"Id":112233,"StudentId":123,"LessonId":150,"DisciplineId":234,"Year":2028,"Semester":1}`), &event)
		assert.NoError(t, err)
		assert.Empty(t, event.Parts)

		redisClient, redisMock := redismock.NewClientMock()
		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err = scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	testCases := []struct {
		name  string
		parts []events.ScorePart
		// stored is the projection before the write, expected after it
		stored   projection
		expected projection
		// previous are the stored states that the changed halves replaced, by LessonPart; no entry, no change
		previous map[uint8]events.ScoreValue
	}{
		{
			name:  "write score",
			parts: []events.ScorePart{makePart(1, events.ScoreValue{Value: 2.5})},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "2.5"},
				total:       total(2.5),
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
			},
			previous: map[uint8]events.ScoreValue{1: {IsDeleted: true}},
		},
		{
			// both halves change in one write, with one diff to the total;
			// the update time is the latest of the halves, here the first one's
			name: "write both halves",
			parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
			stored: projection{
				scores:      map[string]string{secondLessonKey: "3"},
				total:       total(3),
				updatedAt:   "1" + strconv.Itoa(int(firstPartUpdatedAt.Unix()-60)),
				disciplines: []string{"234"},
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "2.5", secondLessonKey: "4"},
				total:       total(6.5),
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
			},
			previous: map[uint8]events.ScoreValue{1: {IsDeleted: true}, 2: {Value: 3}},
		},
		{
			// the update time is that of the changed half, not of the later unchanged one
			name: "write one of two halves changed",
			parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
				makePart(2, events.ScoreValue{Value: 5}),
			},
			stored: projection{
				scores:      map[string]string{firstLessonKey: "2.5", secondLessonKey: "7"},
				total:       total(9.5),
				disciplines: []string{"234"},
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "2.5", secondLessonKey: "5"},
				total:       total(7.5),
				updatedAt:   secondPartUpdatedAtValue,
				disciplines: []string{"234"},
			},
			previous: map[uint8]events.ScoreValue{2: {Value: 7}},
		},
		{
			// an absence as stored, and a deletion of a half that the projection does not have:
			// nothing is written, not even the discipline of the student
			name: "write not changed halves",
			parts: []events.ScorePart{
				makePart(1, events.ScoreValue{IsAbsent: true}),
				makePart(2, events.ScoreValue{Value: 2.5, IsDeleted: true}),
			},
			stored: projection{
				scores: map[string]string{firstLessonKey: absentValue},
			},
			expected: projection{
				scores: map[string]string{firstLessonKey: absentValue},
			},
		},
		{
			name:  "write not changed score",
			parts: []events.ScorePart{makePart(1, events.ScoreValue{Value: 2.5})},
			stored: projection{
				scores:    map[string]string{firstLessonKey: "2.5"},
				total:     total(2.5),
				updatedAt: secondPartUpdatedAtValue,
			},
			expected: projection{
				scores:    map[string]string{firstLessonKey: "2.5"},
				total:     total(2.5),
				updatedAt: secondPartUpdatedAtValue,
			},
		},
		{
			name: "delete half next to live one",
			parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 5}),
				makePart(2, events.ScoreValue{IsDeleted: true}),
			},
			stored: projection{
				scores:      map[string]string{firstLessonKey: "4", secondLessonKey: "3.5"},
				total:       total(7.5),
				disciplines: []string{"234"},
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "5"},
				total:       total(5),
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
			},
			previous: map[uint8]events.ScoreValue{1: {Value: 4}, 2: {Value: 3.5}},
		},
		{
			// the diffs of the halves cancel out, so the total is not touched: the student gets no member
			name: "swap values of halves keeps total",
			parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 3.5}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
			stored: projection{
				scores: map[string]string{firstLessonKey: "4", secondLessonKey: "3.5"},
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "3.5", secondLessonKey: "4"},
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
			},
			previous: map[uint8]events.ScoreValue{1: {Value: 4}, 2: {Value: 3.5}},
		},
		{
			// an absent value adds nothing to the total, and replacing one subtracts nothing;
			// the stored update time is newer, so it stays
			name: "write absent",
			parts: []events.ScorePart{
				makePart(1, events.ScoreValue{IsAbsent: true}),
				makePart(2, events.ScoreValue{Value: 3}),
			},
			stored: projection{
				scores:    map[string]string{secondLessonKey: absentValue},
				updatedAt: "2" + strconv.Itoa(int(firstPartUpdatedAt.Unix())),
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: absentValue, secondLessonKey: "3"},
				total:       total(3),
				updatedAt:   "2" + strconv.Itoa(int(firstPartUpdatedAt.Unix())),
				disciplines: []string{"234"},
			},
			previous: map[uint8]events.ScoreValue{1: {IsDeleted: true}, 2: {IsAbsent: true}},
		},
		{
			// values that a float32 does not hold exactly keep every digit, in the hash and in the total
			name:  "write inexact value",
			parts: []events.ScorePart{makePart(1, events.ScoreValue{Value: 3.3})},
			stored: projection{
				scores: map[string]string{firstLessonKey: strconv.FormatFloat(float64(float32(2.2)), 'f', -1, 64)},
				total:  total(float64(float32(2.2)) + 10),
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "3.299999952316284"},
				total:       total(float64(float32(2.2)) + 10 + (-float64(float32(2.2)) + float64(float32(3.3)))),
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
			},
			previous: map[uint8]events.ScoreValue{1: {Value: 2.2}},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
			setProjection(t, redisClient, testCase.stored)

			event := events.ScoreEvent{ScoreHeader: header, Parts: testCase.parts}

			scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
			if len(testCase.previous) != 0 {
				var changes []events.ScorePartChange
				for _, part := range testCase.parts {
					if previous, changed := testCase.previous[part.LessonPart]; changed {
						changes = append(changes, events.ScorePartChange{ScorePart: part, Previous: previous})
					}
				}
				scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
					ScoreHeader: header,
					Parts:       changes,
				}, outboxEntry).Once()
			}

			err := scoreWriter.write(&event)

			assert.NoError(t, err)
			assertProjection(t, redisClient, testCase.expected)
			if len(testCase.previous) == 0 {
				scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
				assert.Zero(t, redisClient.XLen(ctx, ScoreChangesOutboxKey).Val(), "no change, no outbox entry")
			} else {
				assert.Equal(t, int64(1), redisClient.XLen(ctx, ScoreChangesOutboxKey).Val())
			}
		})
	}

	t.Run("stored score is not a number", func(t *testing.T) {
		redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
		stored := projection{
			scores: map[string]string{firstLessonKey: "2.5", secondLessonKey: "four"},
			total:  total(2.5),
		}
		setProjection(t, redisClient, stored)

		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 3}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
		}
		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&event)

		assert.ErrorContains(t, err, "stored score is not a number: "+studentDisciplineScoresKey+" "+secondLessonKey)
		// the script checks every half before it writes any
		assertProjection(t, redisClient, stored)
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
		assert.Zero(t, redisClient.XLen(ctx, ScoreChangesOutboxKey).Val())
	})

	t.Run("projection in redis", func(t *testing.T) {
		redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		// both halves of a new lesson score
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
				makePart(2, events.ScoreValue{IsAbsent: true}),
			},
		}
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[0], Previous: events.ScoreValue{IsDeleted: true}},
				{ScorePart: event.Parts[1], Previous: events.ScoreValue{IsDeleted: true}},
			},
		}, outboxEntry).Once()

		expected := projection{
			scores:      map[string]string{firstLessonKey: "2.5", secondLessonKey: absentValue},
			total:       total(2.5),
			updatedAt:   firstPartUpdatedAtValue,
			disciplines: []string{"234"},
		}
		assert.NoError(t, scoreWriter.write(&event))
		assertProjection(t, redisClient, expected)

		// a repeated read changes nothing and reports nothing
		assert.NoError(t, scoreWriter.write(&event))
		assertProjection(t, redisClient, expected)

		// the first half is deleted next to the second one being set
		event = events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{IsDeleted: true}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
		}
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[0], Previous: events.ScoreValue{Value: 2.5}},
				{ScorePart: event.Parts[1], Previous: events.ScoreValue{IsAbsent: true}},
			},
		}, outboxEntry).Once()

		assert.NoError(t, scoreWriter.write(&event))
		expected.scores = map[string]string{secondLessonKey: "4"}
		expected.total = total(4)
		assertProjection(t, redisClient, expected)

		// an outbox entry per change, with the IDs given to the feed writer, and none for the repeated read
		entries, err := redisClient.XRange(ctx, ScoreChangesOutboxKey, "-", "+").Result()
		assert.NoError(t, err)
		assert.Len(t, entries, 2)
		for i, call := range scoresChangesFeedWriter.Calls {
			assert.Equal(t, entries[i].ID, call.Arguments.String(1))
		}
		payload, _ := json.Marshal(&event)
		assert.Equal(t, map[string]any{"event": string(payload), "stored": `["2.5","-999999"]`}, entries[1].Values)
	})

	errorEvent := events.ScoreEvent{
		ScoreHeader: header,
		Parts: []events.ScorePart{
			makePart(1, events.ScoreValue{Value: 2.5}),
			makePart(2, events.ScoreValue{Value: 4, IsDeleted: true}),
		},
	}
	errorEventPayloadBytes, _ := json.Marshal(&errorEvent)
	errorEventPayload := string(errorEventPayloadBytes)
	expectScript := func(redisMock redismock.ClientMock) *redismock.ExpectedCmd {
		return redisMock.ExpectEvalSha(
			scoreWriterScript.Hash(),
			[]string{studentDisciplineScoresKey, disciplineTotalsKey, disciplineSemesterUpdatedAtKey, studentDisciplinesKey, "scores_changes_outbox"},
			uint(123), uint(234), uint8(1), errorEventPayload,
			firstLessonKey, "2.5", firstPartUpdatedAt.Unix(),
			secondLessonKey, "", secondPartUpdatedAt.Unix(),
		)
	}

	t.Run("write score error", func(t *testing.T) {
		expectedError := errors.New("expected error")

		redisClient, redisMock := redismock.NewClientMock()
		expectScript(redisMock).SetErr(expectedError)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&errorEvent)

		assert.Equal(t, expectedError, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	t.Run("unexpected reply of the script", func(t *testing.T) {
		redisClient, redisMock := redismock.NewClientMock()
		expectScript(redisMock).SetVal([]interface{}{"1-1", "2"})

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&errorEvent)

		assert.EqualError(t, err, "ScoreWriter.lua returned 2 values for the outbox entry and 2 halves")
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})
}
