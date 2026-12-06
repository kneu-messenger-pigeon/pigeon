package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redismock/v9"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"strconv"
	"testing"
	"time"
)

func TestWriteScore(t *testing.T) {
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

	newScoreWriter := func(t *testing.T, redisClient redis.UniversalClient) (*ScoreWriter, *MockScoresChangesFeedWriterInterface) {
		scoresChangesFeedWriter := NewMockScoresChangesFeedWriterInterface(t)
		scoreWriter := &ScoreWriter{
			scoresChangesFeedWriter: scoresChangesFeedWriter,
		}
		scoreWriter.setRedis(redisClient)
		return scoreWriter, scoresChangesFeedWriter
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

	t.Run("write score", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).RedisNil()
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).RedisNil()

		redisMock.ExpectTxPipeline()
		redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, firstPartUpdatedAtValue, 0).SetVal("OK")
		redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, 2.5).SetVal(1)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, 2.5, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec()

		redisMock.ExpectSIsMember(studentDisciplinesKey, uint(234)).SetVal(false)
		redisMock.ExpectSAdd(studentDisciplinesKey, uint(234)).SetVal(1)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[0], Previous: events.ScoreValue{IsDeleted: true}},
			},
		}).Once()

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})

	t.Run("write both halves", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).RedisNil()
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).SetVal("3")
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).SetVal("1" + strconv.Itoa(int(firstPartUpdatedAt.Unix()-60)))

		// one transaction for both halves, with one ZINCRBY of their summed diff;
		// the update time is the latest of the halves, here the first one's
		redisMock.ExpectTxPipeline()
		redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, firstPartUpdatedAtValue, 0).SetVal("OK")
		redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, 2.5).SetVal(1)
		redisMock.ExpectHSet(studentDisciplineScoresKey, secondLessonKey, 4.0).SetVal(0)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, 3.5, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec()

		redisMock.ExpectSIsMember(studentDisciplinesKey, uint(234)).SetVal(true)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[0], Previous: events.ScoreValue{IsDeleted: true}},
				{ScorePart: event.Parts[1], Previous: events.ScoreValue{Value: 3}},
			},
		}).Once()

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})

	t.Run("write one of two halves changed", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
				makePart(2, events.ScoreValue{Value: 5}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).SetVal("2.5")
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).SetVal("7")
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).RedisNil()

		// the update time is that of the changed half, not of the later unchanged one
		redisMock.ExpectTxPipeline()
		redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, secondPartUpdatedAtValue, 0).SetVal("OK")
		redisMock.ExpectHSet(studentDisciplineScoresKey, secondLessonKey, 5.0).SetVal(0)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, -2, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec()

		redisMock.ExpectSIsMember(studentDisciplinesKey, uint(234)).SetVal(true)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[1], Previous: events.ScoreValue{Value: 7}},
			},
		}).Once()

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})

	t.Run("write not changed halves", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{IsAbsent: true}),
				// already deleted from storage
				makePart(2, events.ScoreValue{Value: 2.5, IsDeleted: true}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).SetVal(strconv.Itoa(int(IsAbsentScoreValue)))
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).RedisNil()

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	t.Run("write not changed score", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).SetVal("2.5")

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	t.Run("delete half next to live one", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 5}),
				makePart(2, events.ScoreValue{IsDeleted: true}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).SetVal("4")
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).SetVal("3.5")
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).RedisNil()

		redisMock.ExpectTxPipeline()
		redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, firstPartUpdatedAtValue, 0).SetVal("OK")
		redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, 5.0).SetVal(0)
		redisMock.ExpectHDel(studentDisciplineScoresKey, secondLessonKey).SetVal(1)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, -2.5, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec()

		redisMock.ExpectSIsMember(studentDisciplinesKey, uint(234)).SetVal(true)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[0], Previous: events.ScoreValue{Value: 4}},
				{ScorePart: event.Parts[1], Previous: events.ScoreValue{Value: 3.5}},
			},
		}).Once()

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})

	t.Run("swap values of halves keeps total", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 3.5}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).SetVal("4")
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).SetVal("3.5")
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).RedisNil()

		// the diffs of the halves cancel out, so there is no ZINCRBY
		redisMock.ExpectTxPipeline()
		redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, firstPartUpdatedAtValue, 0).SetVal("OK")
		redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, 3.5).SetVal(0)
		redisMock.ExpectHSet(studentDisciplineScoresKey, secondLessonKey, 4.0).SetVal(0)
		redisMock.ExpectTxPipelineExec()

		redisMock.ExpectSIsMember(studentDisciplinesKey, uint(234)).SetVal(true)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[0], Previous: events.ScoreValue{Value: 4}},
				{ScorePart: event.Parts[1], Previous: events.ScoreValue{Value: 3.5}},
			},
		}).Once()

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})

	t.Run("write absent", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{IsAbsent: true}),
				makePart(2, events.ScoreValue{Value: 3}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).RedisNil()
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).SetVal(strconv.Itoa(int(IsAbsentScoreValue)))
		// emulate stored is newer than current one - so no SET operation
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).SetVal("2" + strconv.Itoa(int(firstPartUpdatedAt.Unix())))

		// an absent value adds nothing to the total, and replacing one subtracts nothing
		redisMock.ExpectTxPipeline()
		redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, IsAbsentScoreValue).SetVal(1)
		redisMock.ExpectHSet(studentDisciplineScoresKey, secondLessonKey, 3.0).SetVal(0)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, 3, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec()

		redisMock.ExpectSIsMember(studentDisciplinesKey, uint(234)).SetVal(false)
		redisMock.ExpectSAdd(studentDisciplinesKey, uint(234)).SetVal(1)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[0], Previous: events.ScoreValue{IsDeleted: true}},
				{ScorePart: event.Parts[1], Previous: events.ScoreValue{IsAbsent: true}},
			},
		}).Once()

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})

	t.Run("retry when the scores changed meanwhile", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).RedisNil()
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).RedisNil()
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).RedisNil()

		redisMock.ExpectTxPipeline()
		redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, firstPartUpdatedAtValue, 0).SetVal("OK")
		redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, 2.5).SetVal(1)
		redisMock.ExpectHSet(studentDisciplineScoresKey, secondLessonKey, 4.0).SetVal(1)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, 6.5, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec().SetErr(redis.TxFailedErr)

		// another writer has stored the first half meanwhile: the retry writes and reports only the second one
		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).SetVal("2.5")
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).RedisNil()
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).SetVal(firstPartUpdatedAtValue)

		redisMock.ExpectTxPipeline()
		redisMock.ExpectHSet(studentDisciplineScoresKey, secondLessonKey, 4.0).SetVal(1)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, 4, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec()

		redisMock.ExpectSIsMember(studentDisciplinesKey, uint(234)).SetVal(true)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)
		scoresChangesFeedWriter.On("addToQueue", events.ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []events.ScorePartChange{
				{ScorePart: event.Parts[1], Previous: events.ScoreValue{IsDeleted: true}},
			},
		}).Once()

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})

	t.Run("retry when the same halves stored meanwhile", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).RedisNil()
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).RedisNil()
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).RedisNil()

		redisMock.ExpectTxPipeline()
		redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, firstPartUpdatedAtValue, 0).SetVal("OK")
		redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, 2.5).SetVal(1)
		redisMock.ExpectHSet(studentDisciplineScoresKey, secondLessonKey, 4.0).SetVal(1)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, 6.5, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec().SetErr(redis.TxFailedErr)

		// another connector has stored both halves meanwhile, and it reports them: the retry has nothing
		// to write and returns without EXEC, so the changes of the failed attempt must not be reported
		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).SetVal("2.5")
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).SetVal("4")

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&event)

		assert.NoError(t, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	t.Run("give up after max retries of transaction", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		// every attempt queues the writes, but its EXEC fails: nothing is stored, so nothing is reported
		for i := 0; i < maxWriteRetries; i++ {
			redisMock.ExpectWatch(studentDisciplineScoresKey)
			redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).RedisNil()
			redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).RedisNil()

			redisMock.ExpectTxPipeline()
			redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, firstPartUpdatedAtValue, 0).SetVal("OK")
			redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, 2.5).SetVal(1)
			redisMock.ExpectZIncrBy(disciplineTotalsKey, 2.5, "123").SetVal(1)
			redisMock.ExpectTxPipelineExec().SetErr(redis.TxFailedErr)
		}

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&event)

		assert.ErrorIs(t, err, redis.TxFailedErr)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	t.Run("give up after max retries", func(t *testing.T) {
		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		for i := 0; i < maxWriteRetries; i++ {
			redisMock.ExpectWatch(studentDisciplineScoresKey).SetErr(redis.TxFailedErr)
		}

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&event)

		assert.ErrorIs(t, err, redis.TxFailedErr)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	t.Run("error on read score", func(t *testing.T) {
		expectedError := errors.New("expected error")

		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
				makePart(2, events.ScoreValue{Value: 4}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).RedisNil()
		redisMock.ExpectHGet(studentDisciplineScoresKey, secondLessonKey).SetErr(expectedError)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&event)

		assert.Equal(t, expectedError, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	t.Run("write score error", func(t *testing.T) {
		expectedError := errors.New("expected error")

		event := events.ScoreEvent{
			ScoreHeader: header,
			Parts: []events.ScorePart{
				makePart(1, events.ScoreValue{Value: 2.5}),
			},
		}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectWatch(studentDisciplineScoresKey)
		redisMock.ExpectHGet(studentDisciplineScoresKey, firstLessonKey).RedisNil()
		redisMock.ExpectGet(disciplineSemesterUpdatedAtKey).RedisNil()

		redisMock.ExpectTxPipeline()
		redisMock.ExpectSet(disciplineSemesterUpdatedAtKey, firstPartUpdatedAtValue, 0).SetVal("OK")
		redisMock.ExpectHSet(studentDisciplineScoresKey, firstLessonKey, 2.5).SetVal(1)
		redisMock.ExpectZIncrBy(disciplineTotalsKey, 2.5, "123").SetVal(1)
		redisMock.ExpectTxPipelineExec().SetErr(expectedError)

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		err := scoreWriter.write(&event)

		assert.Equal(t, expectedError, err)
		assert.NoError(t, redisMock.ExpectationsWereMet())
		scoresChangesFeedWriter.AssertNotCalled(t, "addToQueue")
	})

	t.Run("projection in redis", func(t *testing.T) {
		ctx := context.Background()
		redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})

		scoreWriter, scoresChangesFeedWriter := newScoreWriter(t, redisClient)

		assertProjection := func(expectedScores map[string]string, expectedTotal float64) {
			assert.Equal(t, expectedScores, redisClient.HGetAll(ctx, studentDisciplineScoresKey).Val())
			assert.Equal(t, expectedTotal, redisClient.ZScore(ctx, disciplineTotalsKey, "123").Val())
			assert.Equal(t, []string{"234"}, redisClient.SMembers(ctx, studentDisciplinesKey).Val())
			assert.Equal(t, firstPartUpdatedAtValue, redisClient.Get(ctx, disciplineSemesterUpdatedAtKey).Val())
		}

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
		}).Once()

		assert.NoError(t, scoreWriter.write(&event))
		assertProjection(map[string]string{firstLessonKey: "2.5", secondLessonKey: "-999999"}, 2.5)

		// a repeated read changes nothing and reports nothing
		assert.NoError(t, scoreWriter.write(&event))
		assertProjection(map[string]string{firstLessonKey: "2.5", secondLessonKey: "-999999"}, 2.5)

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
		}).Once()

		assert.NoError(t, scoreWriter.write(&event))
		assertProjection(map[string]string{secondLessonKey: "4"}, 4)
	})
}
