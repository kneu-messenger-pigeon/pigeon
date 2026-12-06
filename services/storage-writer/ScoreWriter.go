package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
	"strconv"
	"time"
)

const IsAbsentScoreValue = float64(-999999)

const maxWriteRetries = 3

type ScoreWriter struct {
	redis                   redis.UniversalClient
	scoresChangesFeedWriter ScoresChangesFeedWriterInterface
}

func (writer *ScoreWriter) setRedis(redis redis.UniversalClient) {
	writer.redis = redis
}

func (writer *ScoreWriter) getExpectedMessageKey() string {
	return events.ScoreEventName
}

func (writer *ScoreWriter) getExpectedEventType() any {
	return &events.ScoreEvent{}
}

func (writer *ScoreWriter) write(s any) (err error) {
	event := s.(*events.ScoreEvent)
	if len(event.Parts) == 0 {
		// A legacy one-half payload without LessonPart has no half to store.
		return nil
	}

	studentDisciplineScoresKey := fmt.Sprintf("%d:%d:scores:%d:%d", event.Year, event.Semester, event.StudentId, event.DisciplineId)

	disciplineTotalsKey := fmt.Sprintf("%d:%d:totals:%d", event.Year, event.Semester, event.DisciplineId)

	disciplineLastUpdateAtKey := fmt.Sprintf("%d:discipline_semester_updated_at:%d", event.Year, event.DisciplineId)

	studentDisciplinesKey := fmt.Sprintf("%d:%d:student_disciplines:%d", event.Year, event.Semester, event.StudentId)
	studentKey := strconv.Itoa(int(event.StudentId))

	var changes []events.ScorePartChange
	ctx := context.Background()
	// The projection keeps each half in its own field of the student's discipline hash,
	// so one transaction on that hash compares and writes all halves of the event together.
	writeValueFunc := func(tx *redis.Tx) (err error) {
		// Collected anew on every attempt: a retry reads the state that another writer has just changed.
		attemptChanges := make([]events.ScorePartChange, 0, len(event.Parts))
		scoreDiff := float64(0)
		var lastUpdatedAt time.Time

		var storedValue float64
		for _, part := range event.Parts {
			storedValue, err = tx.HGet(ctx, studentDisciplineScoresKey, getScoreLessonKey(event.LessonId, part.LessonPart)).Float64()
			storedIsDeleted := errors.Is(err, redis.Nil)
			if err != nil && !storedIsDeleted {
				return err
			}
			newValue := makeScoreStorageValue(part.ScoreValue)

			if part.IsDeleted == storedIsDeleted && newValue == storedValue {
				// do nothing, storage state equal to event (value match or already deleted form storage)
				continue
			}

			if storedValue != IsAbsentScoreValue {
				scoreDiff -= storedValue
			}
			if newValue != IsAbsentScoreValue {
				scoreDiff += newValue
			}
			if part.UpdatedAt.After(lastUpdatedAt) {
				lastUpdatedAt = part.UpdatedAt
			}

			attemptChanges = append(attemptChanges, events.ScorePartChange{
				ScorePart: part,
				Previous:  makeStoredScoreValue(storedValue, storedIsDeleted),
			})
		}

		if len(attemptChanges) == 0 {
			return nil
		}

		disciplineLastUpdateStoredValue := tx.Get(ctx, disciplineLastUpdateAtKey).Val()
		disciplineLastUpdateNewValue := fmt.Sprintf("%d%d", event.Semester, lastUpdatedAt.Unix())

		_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			if disciplineLastUpdateNewValue > disciplineLastUpdateStoredValue {
				pipe.Set(ctx, disciplineLastUpdateAtKey, disciplineLastUpdateNewValue, 0)
			}

			for _, change := range attemptChanges {
				lessonKey := getScoreLessonKey(event.LessonId, change.LessonPart)
				if change.IsDeleted {
					pipe.HDel(ctx, studentDisciplineScoresKey, lessonKey)
				} else {
					pipe.HSet(ctx, studentDisciplineScoresKey, lessonKey, makeScoreStorageValue(change.ScoreValue))
				}
			}

			if scoreDiff != 0 {
				pipe.ZIncrBy(ctx, disciplineTotalsKey, scoreDiff, studentKey)
			}
			return nil
		})
		if err == nil {
			changes = attemptChanges
		}
		return err
	}

	// Retry if the key has been changed.
	for i := 0; i < maxWriteRetries; i++ {
		err = writer.redis.Watch(ctx, writeValueFunc, studentDisciplineScoresKey)
		if err == nil || !errors.Is(err, redis.TxFailedErr) {
			break
		}
	}

	if len(changes) != 0 && err == nil {
		var isMember bool
		isMember, err = writer.redis.SIsMember(ctx, studentDisciplinesKey, event.DisciplineId).Result()
		if !isMember {
			err = writer.redis.SAdd(ctx, studentDisciplinesKey, event.DisciplineId).Err()
		}

		// One change event per (student, lesson), the granularity of the feed's message key:
		// the halves that this event changed, in the order of event.Parts, that is by LessonPart.
		writer.scoresChangesFeedWriter.addToQueue(events.ScoreChangedEvent{
			ScoreHeader: event.ScoreHeader,
			Parts:       changes,
		})
	}
	return err
}

// getScoreLessonKey is the field of a half in the student's discipline scores hash:
// the projection stays per half, whatever the granularity of the events.
func getScoreLessonKey(lessonId uint, lessonPart uint8) string {
	return fmt.Sprintf("%d:%d", lessonId, lessonPart)
}

func makeScoreStorageValue(score events.ScoreValue) float64 {
	if score.IsDeleted {
		return 0
	} else if score.IsAbsent {
		return IsAbsentScoreValue
	} else {
		return float64(score.Value)
	}
}

// makeStoredScoreValue turns what the hash holds for a half back into a ScoreValue:
// the state that a change replaces.
func makeStoredScoreValue(storedValue float64, storedIsDeleted bool) events.ScoreValue {
	if storedValue == IsAbsentScoreValue {
		return events.ScoreValue{IsAbsent: true, IsDeleted: storedIsDeleted}
	}
	return events.ScoreValue{Value: float32(storedValue), IsDeleted: storedIsDeleted}
}
