package clientframework

import (
	"context"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"github.com/redis/go-redis/v9"
	"log/slog"
	"strconv"
	"time"
)

const IsAbsentScoreValue = "H"
const IsDeletedScoreValue = "D"

const ScoreFirstFieldName = "f"
const ScoreSecondFieldName = "s"

type ScoreChangeEventComposer struct {
	log           *slog.Logger
	redis         redis.UniversalClient
	storageExpire time.Duration
}

func (composer *ScoreChangeEventComposer) SavePreviousScore(event *events.ScoreChangedEvent) {
	ctx := context.Background()
	storageScoreKey := composer.getStorageKey(event)

	if len(event.Parts) == 0 {
		composer.log.Warn(
			"score change without lesson parts, skipped",
			"lesson_id", event.LessonId, "student_id", event.StudentId, "discipline_id", event.DisciplineId,
		)
		return
	}

	/** Start section: Write new previous value of each changed half to storage if there is no other value */
	// The event carries every half of the lesson that changed, each with its own previous value,
	// so the previous values of both halves are saved at once.
	isFieldSet := false
	for _, part := range event.Parts {
		var changedScoreFieldName string
		if part.LessonPart == 1 {
			changedScoreFieldName = ScoreFirstFieldName
		} else if part.LessonPart == 2 {
			changedScoreFieldName = ScoreSecondFieldName
		} else {
			// a wrong half must not cost the previous value of the other half
			composer.log.Warn(
				"wrong lesson part, skipped", "lesson_part", part.LessonPart,
				"lesson_id", event.LessonId, "student_id", event.StudentId, "discipline_id", event.DisciplineId,
			)
			continue
		}

		var scoreValueToSet string
		if part.Previous.IsDeleted {
			scoreValueToSet = IsDeletedScoreValue
		} else if part.Previous.IsAbsent {
			scoreValueToSet = IsAbsentScoreValue
		} else {
			scoreValueToSet = strconv.FormatFloat(float64(part.Previous.Value), 'f', -1, 32)
		}

		result, redisErr := composer.redis.HSetNX(ctx, storageScoreKey, changedScoreFieldName, scoreValueToSet).Result()
		isFieldSet = isFieldSet || result
		composer.logRedisError(redisErr, storageScoreKey)
	}

	if isFieldSet {
		composer.logRedisError(composer.redis.Expire(ctx, storageScoreKey, composer.storageExpire).Err(), storageScoreKey)
	} else {
		// A key whose Expire was lost would never expire, as no later HSETNX sets a field again:
		// EXPIRE NX gives such a key its TTL and leaves a key that has one as it is.
		composer.logRedisError(composer.redis.ExpireNX(ctx, storageScoreKey, composer.storageExpire).Err(), storageScoreKey)
	}
}

func (composer *ScoreChangeEventComposer) Compose(event *events.ScoreChangedEvent, currentScore *scoreapi.Score) *scoreapi.Score {
	ctx := context.Background()
	storageScoreKey := composer.getStorageKey(event)

	/** Read value from storage */
	previousScore := scoreapi.Score{
		Lesson: currentScore.Lesson,
		// fallback value to actual current values if there is no previous value
		FirstScore:  currentScore.FirstScore,
		SecondScore: currentScore.SecondScore,
		IsAbsent:    false,
	}
	for key, value := range composer.redis.HGetAll(ctx, storageScoreKey).Val() {
		if IsAbsentScoreValue == value {
			previousScore.IsAbsent = true
		}

		if key == ScoreFirstFieldName {
			previousScore.FirstScore = parseScore(value)
		} else if key == ScoreSecondFieldName {
			previousScore.SecondScore = parseScore(value)
		}
	}

	return &previousScore
}

func (composer *ScoreChangeEventComposer) getStorageKey(event *events.ScoreChangedEvent) string {
	return fmt.Sprintf("SC:%d:%d", event.LessonId, event.StudentId)
}

func (composer *ScoreChangeEventComposer) logRedisError(redisErr error, storageScoreKey string) {
	if redisErr != nil && redisErr != redis.Nil {
		// a lost HSETNX shows the current score as the previous one in the message of the change; a lost EXPIRE
		// is set by the next event of the score (EXPIRE NX)
		composer.log.Error("previous score write failed", "key", storageScoreKey, "error", redisErr)
	}
}

func parseScore(input string) *float32 {
	if input == IsDeletedScoreValue || input == IsAbsentScoreValue || input == "" {
		return nil
	}

	f64, _ := strconv.ParseFloat(input, 10)
	f32 := float32(f64)
	return &f32
}
