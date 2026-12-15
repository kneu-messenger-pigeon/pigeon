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
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// newTestRedis is the Redis of one test: a miniredis, or the Redis at REDIS_ADDR, flushed,
// to run ScoreWriter.lua on the Lua of a real Redis:
//
//	REDIS_ADDR=localhost:6379 go test -tags test -run TestWriteScore ./services/score-storage/writer
func newTestRedis(t *testing.T) *redis.Client {
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		return redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	}
	redisClient := redis.NewClient(&redis.Options{Addr: addr})
	if err := redisClient.FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	return redisClient
}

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
	scoreVersionsKey := "2028:1:score_versions:123:234"
	firstPartUpdatedAtValue := "1" + strconv.Itoa(int(firstPartUpdatedAt.Unix()))
	secondPartUpdatedAtValue := "1" + strconv.Itoa(int(secondPartUpdatedAt.Unix()))

	absentValue := strconv.Itoa(int(IsAbsentScoreValue))

	// version is what the projection keeps as the update time of a half's stored state
	version := func(updatedAt time.Time) string {
		return strconv.FormatInt(updatedAt.Unix(), 10)
	}
	firstPartVersion := version(firstPartUpdatedAt)
	secondPartVersion := version(secondPartUpdatedAt)
	// an hour before the first half was updated: an older copy of the DB has it
	olderUpdatedAt := firstPartUpdatedAt.Add(-time.Hour)
	updatedAt := func(part events.ScorePart, updatedAt time.Time) events.ScorePart {
		part.UpdatedAt = updatedAt
		return part
	}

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
		// versions are the update times of the halves' stored states, deleted halves' too
		versions map[string]string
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
		if len(stored.versions) != 0 {
			assert.NoError(t, redisClient.HSet(ctx, scoreVersionsKey, stored.versions).Err())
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

		versions := redisClient.HGetAll(ctx, scoreVersionsKey).Val()
		if expected.versions == nil {
			expected.versions = map[string]string{}
		}
		assert.Equal(t, expected.versions, versions)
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
		scoresChangesFeedWriter.AssertNumberOfCalls(t, "addToQueue", 0)
	})

	testCases := []struct {
		name  string
		parts []events.ScorePart
		// stored is the projection before the write, expected after it
		stored   projection
		expected projection
		// previous are the stored states that the changed halves replaced, by LessonPart; no entry, no change
		previous map[uint8]events.ScoreValue
		// outboxStored is the field "stored" of the outbox entry, when the case checks it
		outboxStored string
		// stale is how many halves the write rejects as older than the stored state
		stale uint64
	}{
		{
			name:  "write score",
			parts: []events.ScorePart{makePart(1, events.ScoreValue{Value: 2.5})},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "2.5"},
				total:       total(2.5),
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
				versions:    map[string]string{firstLessonKey: firstPartVersion},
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
				versions:    map[string]string{firstLessonKey: firstPartVersion, secondLessonKey: secondPartVersion},
			},
			previous: map[uint8]events.ScoreValue{1: {IsDeleted: true}, 2: {Value: 3}},
		},
		{
			// the update time is that of the changed half, not of the later unchanged one;
			// the unchanged half has no stored time yet, as a score from before the times: it gets one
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
				versions:    map[string]string{firstLessonKey: firstPartVersion, secondLessonKey: secondPartVersion},
			},
			previous: map[uint8]events.ScoreValue{2: {Value: 7}},
		},
		{
			// an absence as stored, and a deletion of a half that the projection does not have:
			// only the time of the stored absence is written, not even the discipline of the student,
			// and no tombstone for a half that has no score
			name: "write not changed halves",
			parts: []events.ScorePart{
				makePart(1, events.ScoreValue{IsAbsent: true}),
				makePart(2, events.ScoreValue{Value: 2.5, IsDeleted: true}),
			},
			stored: projection{
				scores: map[string]string{firstLessonKey: absentValue},
			},
			expected: projection{
				scores:   map[string]string{firstLessonKey: absentValue},
				versions: map[string]string{firstLessonKey: firstPartVersion},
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
				versions:  map[string]string{firstLessonKey: firstPartVersion},
			},
		},
		{
			// the deleted half keeps its time, as a tombstone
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
				versions:    map[string]string{firstLessonKey: firstPartVersion, secondLessonKey: secondPartVersion},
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
				versions:    map[string]string{firstLessonKey: firstPartVersion, secondLessonKey: secondPartVersion},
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
				versions:    map[string]string{firstLessonKey: firstPartVersion, secondLessonKey: secondPartVersion},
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
				versions:    map[string]string{firstLessonKey: firstPartVersion},
			},
			previous: map[uint8]events.ScoreValue{1: {Value: 2.2}},
		},
		{
			// the import of a copy of the DB taken before the edit that the projection holds
			name:  "reject older half",
			parts: []events.ScorePart{updatedAt(makePart(1, events.ScoreValue{Value: 4}), olderUpdatedAt)},
			stored: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			expected: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			stale: 1,
		},
		{
			// a tie applies: one time, two states is a change that left REGDATE as it was
			name:  "apply half of the stored time",
			parts: []events.ScorePart{makePart(1, events.ScoreValue{Value: 4})},
			stored: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "4"},
				total:       total(4),
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
				versions:    map[string]string{firstLessonKey: firstPartVersion},
			},
			previous: map[uint8]events.ScoreValue{1: {Value: 5}},
		},
		{
			name:  "apply newer half",
			parts: []events.ScorePart{makePart(1, events.ScoreValue{Value: 4})},
			stored: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: version(olderUpdatedAt)},
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "4"},
				total:       total(4),
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
				versions:    map[string]string{firstLessonKey: firstPartVersion},
			},
			previous: map[uint8]events.ScoreValue{1: {Value: 5}},
		},
		{
			// the deletion of a lesson may leave REGDATE as it was: it is still applied, and the time stays
			name:  "delete half of the stored time",
			parts: []events.ScorePart{makePart(1, events.ScoreValue{Value: 5, IsDeleted: true})},
			stored: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			expected: projection{
				total:       total(0),
				updatedAt:   firstPartUpdatedAtValue,
				disciplines: []string{"234"},
				versions:    map[string]string{firstLessonKey: firstPartVersion},
			},
			previous: map[uint8]events.ScoreValue{1: {Value: 5}},
		},
		{
			name:  "reject older deletion",
			parts: []events.ScorePart{updatedAt(makePart(1, events.ScoreValue{IsDeleted: true}), olderUpdatedAt)},
			stored: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			expected: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			stale: 1,
		},
		{
			// the tombstone of a deleted half rejects a score from before the deletion
			name:  "reject older half after deletion",
			parts: []events.ScorePart{updatedAt(makePart(1, events.ScoreValue{Value: 4}), olderUpdatedAt)},
			stored: projection{
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			expected: projection{
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			stale: 1,
		},
		{
			// a deleted half that is deleted again later keeps the later time
			name:  "delete deleted half later",
			parts: []events.ScorePart{makePart(1, events.ScoreValue{IsDeleted: true})},
			stored: projection{
				versions: map[string]string{firstLessonKey: version(olderUpdatedAt)},
			},
			expected: projection{
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
		},
		{
			// a stale half that matches the stored state changes nothing, so it is not counted, and the time stays
			name:  "older half as stored",
			parts: []events.ScorePart{updatedAt(makePart(1, events.ScoreValue{Value: 5}), olderUpdatedAt)},
			stored: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			expected: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
		},
		{
			// an event without an update time is applied and leaves the stored time as it is;
			// it still sets the discipline's update time, as before the times were kept
			name:  "apply half of unknown time",
			parts: []events.ScorePart{updatedAt(makePart(1, events.ScoreValue{Value: 4}), time.Time{})},
			stored: projection{
				scores:   map[string]string{firstLessonKey: "5"},
				total:    total(5),
				versions: map[string]string{firstLessonKey: firstPartVersion},
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "4"},
				total:       total(4),
				updatedAt:   "1" + strconv.FormatInt(time.Time{}.Unix(), 10),
				disciplines: []string{"234"},
				versions:    map[string]string{firstLessonKey: firstPartVersion},
			},
			previous: map[uint8]events.ScoreValue{1: {Value: 5}},
		},
		{
			name:  "unknown time keeps no time",
			parts: []events.ScorePart{updatedAt(makePart(1, events.ScoreValue{Value: 4}), time.Time{})},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "4"},
				total:       total(4),
				updatedAt:   "1" + strconv.FormatInt(time.Time{}.Unix(), 10),
				disciplines: []string{"234"},
			},
			previous: map[uint8]events.ScoreValue{1: {IsDeleted: true}},
		},
		{
			// the stale half is rejected and the other one written: the outbox entry has "=" for the rejected one,
			// as for an unchanged half, and the change event only the written one
			name: "reject one of two halves",
			parts: []events.ScorePart{
				updatedAt(makePart(1, events.ScoreValue{Value: 4}), olderUpdatedAt),
				makePart(2, events.ScoreValue{Value: 4}),
			},
			stored: projection{
				scores:      map[string]string{firstLessonKey: "5", secondLessonKey: "3"},
				total:       total(8),
				disciplines: []string{"234"},
				versions:    map[string]string{firstLessonKey: firstPartVersion, secondLessonKey: version(olderUpdatedAt)},
			},
			expected: projection{
				scores:      map[string]string{firstLessonKey: "5", secondLessonKey: "4"},
				total:       total(9),
				updatedAt:   secondPartUpdatedAtValue,
				disciplines: []string{"234"},
				versions:    map[string]string{firstLessonKey: firstPartVersion, secondLessonKey: secondPartVersion},
			},
			previous:     map[uint8]events.ScoreValue{2: {Value: 3}},
			outboxStored: `["=","3"]`,
			stale:        1,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			redisClient := newTestRedis(t)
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

			staleBefore := unknownStaleScoresCount.Get()
			err := scoreWriter.write(&event)

			assert.NoError(t, err)
			assertProjection(t, redisClient, testCase.expected)
			// the header has no ScoreSource
			assert.Equal(t, testCase.stale, unknownStaleScoresCount.Get()-staleBefore, "stale halves")
			if len(testCase.previous) == 0 {
				scoresChangesFeedWriter.AssertNumberOfCalls(t, "addToQueue", 0)
				assert.Zero(t, redisClient.XLen(ctx, ScoreChangesOutboxKey).Val(), "no change, no outbox entry")
			} else {
				entries := redisClient.XRange(ctx, ScoreChangesOutboxKey, "-", "+").Val()
				if assert.Len(t, entries, 1) && testCase.outboxStored != "" {
					assert.Equal(t, testCase.outboxStored, entries[0].Values["stored"])
				}
			}
		})
	}

	t.Run("stored score is not a number", func(t *testing.T) {
		redisClient := newTestRedis(t)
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
		scoresChangesFeedWriter.AssertNumberOfCalls(t, "addToQueue", 0)
		assert.Zero(t, redisClient.XLen(ctx, ScoreChangesOutboxKey).Val())
	})

	t.Run("projection in redis", func(t *testing.T) {
		redisClient := newTestRedis(t)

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
			versions:    map[string]string{firstLessonKey: firstPartVersion, secondLessonKey: secondPartVersion},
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

	t.Run("older copy of the DB after a realtime edit", func(t *testing.T) {
		redisClient := newTestRedis(t)
		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
		scoresChangesFeedWriter.On("addToQueue", mock.Anything, outboxEntry)

		at := func(hour int, minute int) time.Time {
			return time.Date(2028, time.Month(11), 12, hour, minute, 0, 0, time.Local)
		}
		write := func(source events.ScoreSource, value events.ScoreValue, updatedAt time.Time) {
			sourceHeader := header
			sourceHeader.ScoreSource = source
			event := events.ScoreEvent{
				ScoreHeader: sourceHeader,
				Parts:       []events.ScorePart{{Id: 112231, LessonPart: 1, ScoreValue: value, UpdatedAt: updatedAt}},
			}
			assert.NoError(t, scoreWriter.write(&event))
		}
		assertScore := func(expected map[string]string, changes int) {
			assert.Equal(t, expected, redisClient.HGetAll(ctx, studentDisciplineScoresKey).Val())
			assert.Len(t, scoresChangesFeedWriter.Calls, changes, "change events")
		}

		realtimeStale, secondaryStale := realtimeStaleScoresCount.Get(), secondaryStaleScoresCount.Get()

		// 09:50 a teacher sets 4, realtime-importer writes it
		write(events.Realtime, events.ScoreValue{Value: 4}, at(9, 50))
		assertScore(map[string]string{firstLessonKey: "4"}, 1)

		// the copy of the DB is taken at 10:00; at 10:02 the teacher corrects the score to 5
		write(events.Realtime, events.ScoreValue{Value: 5}, at(10, 2))
		assertScore(map[string]string{firstLessonKey: "5"}, 2)

		// then the import of the copy brings 4 again: rejected, with no change event
		write(events.Secondary, events.ScoreValue{Value: 4}, at(9, 50))
		assertScore(map[string]string{firstLessonKey: "5"}, 2)
		assert.Equal(t, secondaryStale+1, secondaryStaleScoresCount.Get())

		// the lesson is deleted, REGDATE left as it was: the deletion is applied
		write(events.Realtime, events.ScoreValue{Value: 5, IsDeleted: true}, at(10, 2))
		assertScore(map[string]string{}, 3)

		// a read of the realtime importer from before the deletion comes late: the tombstone rejects it
		write(events.Realtime, events.ScoreValue{Value: 4}, at(9, 50))
		assertScore(map[string]string{}, 3)
		assert.Equal(t, realtimeStale+1, realtimeStaleScoresCount.Get())

		// the change of the year deletes every key of the projection, the times too:
		// all start with the year, but the outbox, which is not the projection's
		keys := redisClient.Keys(ctx, "*").Val()
		for _, key := range keys {
			if key != ScoreChangesOutboxKey {
				assert.True(t, strings.HasPrefix(key, "2028:"), key)
			}
		}
		assert.Contains(t, keys, scoreVersionsKey)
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
			[]string{
				studentDisciplineScoresKey, disciplineTotalsKey, disciplineSemesterUpdatedAtKey, studentDisciplinesKey,
				"scores_changes_outbox", scoreVersionsKey,
			},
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
		scoresChangesFeedWriter.AssertNumberOfCalls(t, "addToQueue", 0)
	})

	t.Run("unexpected reply of the script", func(t *testing.T) {
		redisClient, redisMock := redismock.NewClientMock()
		expectScript(redisMock).SetVal([]interface{}{"1-1", "2"})

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&errorEvent)

		assert.EqualError(t, err, "ScoreWriter.lua returned 2 values for the outbox entry and 2 halves")
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNumberOfCalls(t, "addToQueue", 0)
	})
}
