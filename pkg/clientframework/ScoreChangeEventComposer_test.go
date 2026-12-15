package clientframework

import (
	"bytes"
	"context"
	"fmt"
	"github.com/alicebob/miniredis/v2"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"testing"
	"time"
)

func TestScoreChangeEventComposer_Compose(t *testing.T) {
	expectedExpire := time.Minute
	updatedAt := time.Date(2028, time.Month(11), 18, 14, 30, 40, 0, time.Local)

	newMiniRedis := func(t *testing.T) *redis.Client {
		return redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    miniredis.RunT(t).Addr(),
		})
	}

	t.Run("empty_storage_single_event", func(t *testing.T) {
		t.Run("create_and_delete_score", func(t *testing.T) {
			createdEvent := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     150,
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1,
							ScoreValue: events.ScoreValue{
								Value:     2.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			createdScore := &scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(createdEvent.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2.5),
			}

			deletedEvent := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     150,
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1,
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  false,
								IsDeleted: true,
							},
							UpdatedAt: updatedAt.Add(time.Second),
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			deletedScore := &scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(createdEvent.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			actualAfterCreated := composer.Compose(createdEvent, createdScore)
			fmt.Printf("%v\n", actualAfterCreated)
			actualAfterDeleted := composer.Compose(deletedEvent, deletedScore)
			fmt.Printf("%v\n", actualAfterDeleted)
			assert.True(t, actualAfterDeleted.IsDeleted())
			assert.True(t, deletedScore.IsEqual(actualAfterDeleted))
			redisS := composer.redis.HGetAll(context.Background(), "SC:150:123").Val()
			fmt.Printf("%v\n", redisS)

			assert.Empty(t, out.String())
		})

		t.Run("only_first_lesson_part__score_with_empty_storage", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     150,
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1,
							ScoreValue: events.ScoreValue{
								Value:     2.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     1,
							IsAbsent:  false,
							IsDeleted: false,
						},
					},
				},
			}

			currentScore := &scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2.5),
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson:     currentScore.Lesson,
				FirstScore: &event.Parts[0].Previous.Value,
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.SavePreviousScore(event)
			storageKey := composer.getStorageKey(event)
			assert.Equal(t, map[string]string{"f": "1"}, composer.redis.HGetAll(context.Background(), storageKey).Val())
			assert.Equal(t, expectedExpire, composer.redis.TTL(context.Background(), storageKey).Val())

			actualPreviousScore := composer.Compose(event, currentScore)
			assert.Equal(t, expectedPreviousScore, *actualPreviousScore)
			assert.Empty(t, out.String())
		})

		t.Run("only_second_lesson_part_score_with_empty_storage", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2,
							ScoreValue: events.ScoreValue{
								Value:     2.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     1,
							IsAbsent:  false,
							IsDeleted: false,
						},
					},
				},
			}

			currentScore := &scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				SecondScore: floatPointer(2.5),
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson:      currentScore.Lesson,
				SecondScore: &event.Parts[0].Previous.Value,
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.SavePreviousScore(event)
			actualPreviousScore := composer.Compose(event, currentScore)

			assert.Equal(t, expectedPreviousScore, *actualPreviousScore)
			assert.Empty(t, out.String())
		})

		t.Run("both_lesson_parts_scores_with_empty_storage", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2,
							ScoreValue: events.ScoreValue{
								Value:     2.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     1.5,
							IsAbsent:  false,
							IsDeleted: false,
						},
					},
				},
			}

			currentScore := &scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore:  floatPointer(0.5),
				SecondScore: floatPointer(1),
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson:      currentScore.Lesson,
				FirstScore:  floatPointer(0.5),
				SecondScore: floatPointer(1.5),
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.SavePreviousScore(event)
			actualPreviousScore := composer.Compose(event, currentScore)

			assert.Equal(t, expectedPreviousScore, *actualPreviousScore)
			assert.Empty(t, out.String())
		})

		t.Run("both_lesson_parts_changed_in_one_event_with_empty_storage", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1,
							ScoreValue: events.ScoreValue{
								Value: 2.5,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value: 1.5,
						},
					},
					{
						ScorePart: events.ScorePart{
							Id:         112234,
							LessonPart: 2,
							ScoreValue: events.ScoreValue{
								Value: 3,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							IsDeleted: true,
						},
					},
				},
			}

			currentScore := &scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore:  floatPointer(2.5),
				SecondScore: floatPointer(3),
			}

			// the first half was 1.5 and the second one did not exist: both come from the one event
			expectedPreviousScore := scoreapi.Score{
				Lesson:     currentScore.Lesson,
				FirstScore: floatPointer(1.5),
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.SavePreviousScore(event)
			storageKey := composer.getStorageKey(event)
			assert.Equal(
				t, map[string]string{"f": "1.5", "s": IsDeletedScoreValue},
				composer.redis.HGetAll(context.Background(), storageKey).Val(),
			)
			assert.Equal(t, expectedExpire, composer.redis.TTL(context.Background(), storageKey).Val())

			actualPreviousScore := composer.Compose(event, currentScore)
			assert.Equal(t, expectedPreviousScore, *actualPreviousScore)
			assert.Empty(t, out.String())
		})

		t.Run("add_absent_event_with_empty_storage", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2,
							ScoreValue: events.ScoreValue{
								IsAbsent:  true,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			currentScore := &scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				IsAbsent: true,
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson: currentScore.Lesson,
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.SavePreviousScore(event)
			actualPreviousScore := composer.Compose(event, currentScore)

			assert.Equal(t, expectedPreviousScore, *actualPreviousScore)
			assert.Empty(t, out.String())
			assert.NotEqual(t, expectedPreviousScore.IsAbsent, currentScore.IsAbsent)
			assert.NotEqual(t, expectedPreviousScore.IsDeleted(), currentScore.IsDeleted())
		})

		t.Run("remove_absent_event_with_empty_storage", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1,
							ScoreValue: events.ScoreValue{
								Value:     2,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							IsAbsent:  true,
							IsDeleted: false,
						},
					},
				},
			}

			currentScore := &scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2),
				IsAbsent:   false,
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson:   currentScore.Lesson,
				IsAbsent: true,
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.SavePreviousScore(event)
			actualPreviousScore := composer.Compose(event, currentScore)

			assert.Equal(t, expectedPreviousScore, *actualPreviousScore)
			assert.Empty(t, out.String())
		})
	})

	t.Run("error", func(t *testing.T) {

		t.Run("wrong_lesson_part", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 5,
							UpdatedAt:  updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     2,
							IsDeleted: false,
						},
					},
				},
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.SavePreviousScore(event)
			assert.Equal(
				t,
				`{"level":"WARN","msg":"wrong lesson part, skipped","lesson_part":5,"lesson_id":154,"student_id":143,"discipline_id":234}`+"\n",
				out.String(),
			)
			assert.Zero(t, composer.redis.Exists(context.Background(), composer.getStorageKey(event)).Val())
		})

		t.Run("no_lesson_parts", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
				},
			}

			// no Redis client: any Redis call would panic
			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log: logging.NewWithoutTime(out),
			}

			composer.SavePreviousScore(event)
			assert.Equal(
				t,
				`{"level":"WARN","msg":"score change without lesson parts, skipped","lesson_id":154,"student_id":143,"discipline_id":234}`+"\n",
				out.String(),
			)
		})

		t.Run("wrong_lesson_part_next_to_good_one", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2,
							UpdatedAt:  updatedAt,
						},
						Previous: events.ScoreValue{
							IsAbsent: true,
						},
					},
					{
						ScorePart: events.ScorePart{
							Id:         112234,
							LessonPart: 5,
							UpdatedAt:  updatedAt,
						},
						Previous: events.ScoreValue{
							Value: 2,
						},
					},
				},
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.SavePreviousScore(event)
			assert.Equal(
				t,
				`{"level":"WARN","msg":"wrong lesson part, skipped","lesson_part":5,"lesson_id":154,"student_id":143,"discipline_id":234}`+"\n",
				out.String(),
			)

			// the good half is still saved
			storageKey := composer.getStorageKey(event)
			assert.Equal(
				t, map[string]string{"s": IsAbsentScoreValue},
				composer.redis.HGetAll(context.Background(), storageKey).Val(),
			)
			assert.Equal(t, expectedExpire, composer.redis.TTL(context.Background(), storageKey).Val())
		})

		t.Run("redis_error", func(t *testing.T) {
			event := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    143,
					LessonId:     154,
					DisciplineId: 234,
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1,
							UpdatedAt:  updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     2,
							IsDeleted: false,
						},
					},
				},
			}

			currentScore := &scoreapi.Score{
				Lesson:     scoreapi.Lesson{},
				FirstScore: floatPointer(2),
				IsAbsent:   false,
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson:      currentScore.Lesson,
				FirstScore:  currentScore.FirstScore,
				SecondScore: currentScore.SecondScore,
				IsAbsent:    false,
			}

			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			composer.redis.Set(context.Background(), composer.getStorageKey(event), "string-not-hash-value", 0)

			composer.SavePreviousScore(event)
			actualPreviousScore := composer.Compose(event, currentScore)

			assert.Equal(t, expectedPreviousScore, *actualPreviousScore)
			expectedError := `{"level":"ERROR","msg":"previous score write failed","key":"SC:154:143",` +
				`"error":"WRONGTYPE Operation against a key holding the wrong kind of value"}` + "\n"
			assert.Equal(t, expectedError, out.String())
		})
	})

	t.Run("storage_ttl", func(t *testing.T) {
		event := &events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{
				StudentId:    143,
				LessonId:     154,
				DisciplineId: 234,
				Year:         2028,
				Semester:     1,
				SyncedAt:     updatedAt.Add(time.Second * 3),
			},
			Parts: []events.ScorePartChange{
				{
					ScorePart: events.ScorePart{
						Id:         112233,
						LessonPart: 1,
						ScoreValue: events.ScoreValue{
							Value: 2.5,
						},
						UpdatedAt: updatedAt,
					},
					Previous: events.ScoreValue{
						Value: 1.5,
					},
				},
				{
					ScorePart: events.ScorePart{
						Id:         112234,
						LessonPart: 2,
						ScoreValue: events.ScoreValue{
							Value: 3,
						},
						UpdatedAt: updatedAt,
					},
					Previous: events.ScoreValue{
						IsDeleted: true,
					},
				},
			},
		}

		t.Run("first_part_newly_set_second_part_stored", func(t *testing.T) {
			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			ctx := context.Background()
			storageKey := composer.getStorageKey(event)
			composer.redis.HSet(ctx, storageKey, ScoreSecondFieldName, "2")
			composer.redis.Expire(ctx, storageKey, time.Second*10)

			composer.SavePreviousScore(event)

			assert.Equal(
				t, map[string]string{"f": "1.5", "s": "2"},
				composer.redis.HGetAll(ctx, storageKey).Val(),
			)
			// the first half is newly saved, so the timeframe is refreshed although the second half was stored
			assert.Equal(t, expectedExpire, composer.redis.TTL(ctx, storageKey).Val())
			assert.Empty(t, out.String())
		})

		t.Run("nothing_newly_set_key_without_ttl", func(t *testing.T) {
			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			// both halves are stored, but the Expire after their HSETNX was lost
			ctx := context.Background()
			storageKey := composer.getStorageKey(event)
			composer.redis.HSet(ctx, storageKey, ScoreFirstFieldName, "1", ScoreSecondFieldName, "2")

			composer.SavePreviousScore(event)

			assert.Equal(
				t, map[string]string{"f": "1", "s": "2"},
				composer.redis.HGetAll(ctx, storageKey).Val(),
			)
			assert.Equal(t, expectedExpire, composer.redis.TTL(ctx, storageKey).Val())
			assert.Empty(t, out.String())
		})

		t.Run("nothing_newly_set_key_with_ttl", func(t *testing.T) {
			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			ctx := context.Background()
			storageKey := composer.getStorageKey(event)
			composer.redis.HSet(ctx, storageKey, ScoreFirstFieldName, "1", ScoreSecondFieldName, "2")
			composer.redis.Expire(ctx, storageKey, time.Second*10)

			composer.SavePreviousScore(event)

			assert.Equal(
				t, map[string]string{"f": "1", "s": "2"},
				composer.redis.HGetAll(ctx, storageKey).Val(),
			)
			// no previous value is newly saved, so the timeframe is not extended
			assert.Equal(t, time.Second*10, composer.redis.TTL(ctx, storageKey).Val())
			assert.Empty(t, out.String())
		})
	})

	t.Run("multiple_events", func(t *testing.T) {
		t.Run("score1_then_score2_then_score1_remove_score1_remove_score2", func(t *testing.T) {
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(&bytes.Buffer{}),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			lesson := scoreapi.Lesson{
				Id:   150,
				Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
				Type: scoreapi.LessonType{
					Id:        5,
					ShortName: "МК",
					LongName:  "Модульний контроль.",
				},
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson: lesson,
			}

			/** Start step1 */
			step1CurrentScore := &scoreapi.Score{
				Lesson:     lesson,
				FirstScore: floatPointer(2.5),
			}

			step1Score1 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1, // score1
							ScoreValue: events.ScoreValue{
								Value:     2.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step1Score1)

			step1ActualPreviousScore := composer.Compose(step1Score1, step1CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step1ActualPreviousScore)

			/** End step1 */

			/** Start step2 */
			step2CurrentScore := &scoreapi.Score{
				Lesson:      lesson,
				FirstScore:  floatPointer(2.5),
				SecondScore: floatPointer(1.5),
			}

			step2Score2 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2, // score2
							ScoreValue: events.ScoreValue{
								Value:     1.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step2Score2)

			step2ActualPreviousScore := composer.Compose(step2Score2, step2CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step2ActualPreviousScore)
			/** End step2 */

			/** Start step3 */
			step3CurrentScore := &scoreapi.Score{
				Lesson: lesson,
			}

			step3RemoveScore1 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1, // score1
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  false,
								IsDeleted: true,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     step1Score1.Parts[0].Value,
							IsAbsent:  false,
							IsDeleted: false,
						},
					},
				},
			}

			composer.SavePreviousScore(step3RemoveScore1)

			step3ActualPreviousScore := composer.Compose(step3RemoveScore1, step3CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step3ActualPreviousScore)
			/** End step3 */

			/** Start step4 */
			step4CurrentScore := &scoreapi.Score{
				Lesson: lesson,
			}

			step4RemoveScore2 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2, // score2
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  false,
								IsDeleted: true,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     step2Score2.Parts[0].Value,
							IsAbsent:  false,
							IsDeleted: false,
						},
					},
				},
			}

			composer.SavePreviousScore(step4RemoveScore2)

			step4ActualPreviousScore := composer.Compose(step4RemoveScore2, step4CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step4ActualPreviousScore)
			/** End step4 */
		})

		t.Run("score1_then_score2_then_absent_score2", func(t *testing.T) {
			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			lesson := scoreapi.Lesson{
				Id:   150,
				Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
				Type: scoreapi.LessonType{
					Id:        5,
					ShortName: "МК",
					LongName:  "Модульний контроль.",
				},
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson: lesson,
			}

			/** Start step1 */
			step1CurrentScore := &scoreapi.Score{
				Lesson:     lesson,
				FirstScore: floatPointer(2.5),
			}

			step1Score1 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1, // score1
							ScoreValue: events.ScoreValue{
								Value:     2.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step1Score1)

			step1ActualPreviousScore := composer.Compose(step1Score1, step1CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step1ActualPreviousScore)
			/** End step1 */

			/** Start step2 */
			step2CurrentScore := &scoreapi.Score{
				Lesson:      lesson,
				FirstScore:  floatPointer(2.5),
				SecondScore: floatPointer(1.5),
			}

			step2Score2 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2, // score2
							ScoreValue: events.ScoreValue{
								Value:     1.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step2Score2)

			step2ActualPreviousScore := composer.Compose(step2Score2, step2CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step2ActualPreviousScore)
			/** End step2 */

			/** Start step3 */
			step3CurrentScore := &scoreapi.Score{
				Lesson:     lesson,
				FirstScore: floatPointer(2.5),
				IsAbsent:   true,
			}

			step3RemoveScore1 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1, // score1
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  true,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     step1Score1.Parts[0].Value,
							IsAbsent:  false,
							IsDeleted: false,
						},
					},
				},
			}

			composer.SavePreviousScore(step3RemoveScore1)

			step3ActualPreviousScore := composer.Compose(step3RemoveScore1, step3CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step3ActualPreviousScore)
			/** End step3 */
		})

		t.Run("absent1_then_absent2_remove_absent1_remove_absent2", func(t *testing.T) {
			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			lesson := scoreapi.Lesson{
				Id:   150,
				Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
				Type: scoreapi.LessonType{
					Id:        5,
					ShortName: "МК",
					LongName:  "Модульний контроль.",
				},
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson: lesson,
			}

			/** Start step1 */
			step1CurrentScore := &scoreapi.Score{
				Lesson:   lesson,
				IsAbsent: true,
			}

			step1Score1 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1, // score1
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  true,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step1Score1)

			step1ActualPreviousScore := composer.Compose(step1Score1, step1CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step1ActualPreviousScore)
			/** End step1 */

			/** Start step2 */
			step2CurrentScore := &scoreapi.Score{
				Lesson:   lesson,
				IsAbsent: true,
			}

			step2Score2 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2, // score2
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  true,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step2Score2)

			step2ActualPreviousScore := composer.Compose(step2Score2, step2CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step2ActualPreviousScore)
			/** End step2 */

			/** Start step3 */
			step3CurrentScore := &scoreapi.Score{
				Lesson: lesson,
			}

			step3RemoveScore1 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1, // score1
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  false,
								IsDeleted: true,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     step1Score1.Parts[0].Value,
							IsAbsent:  true,
							IsDeleted: false,
						},
					},
				},
			}

			composer.SavePreviousScore(step3RemoveScore1)

			step3ActualPreviousScore := composer.Compose(step3RemoveScore1, step3CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step3ActualPreviousScore)
			/** End step3 */

			/** Start step4 */
			step4CurrentScore := &scoreapi.Score{
				Lesson: lesson,
			}

			step4RemoveScore2 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2, // score2
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  false,
								IsDeleted: true,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     step2Score2.Parts[0].Value,
							IsAbsent:  true,
							IsDeleted: false,
						},
					},
				},
			}

			composer.SavePreviousScore(step4RemoveScore2)

			step4ActualPreviousScore := composer.Compose(step4RemoveScore2, step4CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step4ActualPreviousScore)
			/** End step4 */
		})

		t.Run("score1_and_score2_then_remove_score1_and_score2", func(t *testing.T) {
			miniRedis := miniredis.RunT(t)
			composer := ScoreChangeEventComposer{
				log: logging.NewWithoutTime(&bytes.Buffer{}),
				redis: redis.NewClient(&redis.Options{
					Network: "tcp",
					Addr:    miniRedis.Addr(),
				}),
				storageExpire: expectedExpire,
			}

			lesson := scoreapi.Lesson{
				Id:   150,
				Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
				Type: scoreapi.LessonType{
					Id:        5,
					ShortName: "МК",
					LongName:  "Модульний контроль.",
				},
			}

			header := events.ScoreHeader{
				StudentId:    123,
				LessonId:     uint(lesson.Id),
				DisciplineId: 234,
				Year:         2028,
				Semester:     1,
				SyncedAt:     updatedAt.Add(time.Second * 3),
			}

			// the lesson had no scores before step1, and that stays the previous score for the whole timeframe
			expectedPreviousScore := scoreapi.Score{
				Lesson: lesson,
			}

			/** Start step1 */
			step1CurrentScore := &scoreapi.Score{
				Lesson:      lesson,
				FirstScore:  floatPointer(2.5),
				SecondScore: floatPointer(1.5),
			}

			step1CreateBoth := &events.ScoreChangedEvent{
				ScoreHeader: header,
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1,
							ScoreValue: events.ScoreValue{
								Value: 2.5,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							IsDeleted: true,
						},
					},
					{
						ScorePart: events.ScorePart{
							Id:         112234,
							LessonPart: 2,
							ScoreValue: events.ScoreValue{
								Value: 1.5,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step1CreateBoth)
			step1ActualPreviousScore := composer.Compose(step1CreateBoth, step1CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step1ActualPreviousScore)
			/** End step1 */

			miniRedis.FastForward(time.Second * 10)

			/** Start step2 */
			step2CurrentScore := &scoreapi.Score{
				Lesson: lesson,
			}

			step2RemoveBoth := &events.ScoreChangedEvent{
				ScoreHeader: header,
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1,
							ScoreValue: events.ScoreValue{
								IsDeleted: true,
							},
							UpdatedAt: updatedAt.Add(time.Second * 10),
						},
						Previous: step1CreateBoth.Parts[0].ScoreValue,
					},
					{
						ScorePart: events.ScorePart{
							Id:         112234,
							LessonPart: 2,
							ScoreValue: events.ScoreValue{
								IsDeleted: true,
							},
							UpdatedAt: updatedAt.Add(time.Second * 10),
						},
						Previous: step1CreateBoth.Parts[1].ScoreValue,
					},
				},
			}

			composer.SavePreviousScore(step2RemoveBoth)
			step2ActualPreviousScore := composer.Compose(step2RemoveBoth, step2CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step2ActualPreviousScore)

			// no previous value was newly saved, so the timeframe started by step1 is not extended
			assert.Equal(
				t, expectedExpire-time.Second*10,
				composer.redis.TTL(context.Background(), composer.getStorageKey(step2RemoveBoth)).Val(),
			)
			/** End step2 */
		})

		t.Run("absent1_then_absent2_then_score1", func(t *testing.T) {

		})

		t.Run("score1_then_absent2_then_absent1", func(t *testing.T) {
			out := &bytes.Buffer{}
			composer := ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(out),
				redis:         newMiniRedis(t),
				storageExpire: expectedExpire,
			}

			lesson := scoreapi.Lesson{
				Id:   150,
				Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
				Type: scoreapi.LessonType{
					Id:        5,
					ShortName: "МК",
					LongName:  "Модульний контроль.",
				},
			}

			expectedPreviousScore := scoreapi.Score{
				Lesson: lesson,
			}

			/** Start step1 */
			step1CurrentScore := &scoreapi.Score{
				Lesson:     lesson,
				FirstScore: floatPointer(2.5),
			}

			step1Score1 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1, // score1
							ScoreValue: events.ScoreValue{
								Value:     2.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step1Score1)

			step1ActualPreviousScore := composer.Compose(step1Score1, step1CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step1ActualPreviousScore)
			/** End step1 */

			/** Start step2 */
			step2CurrentScore := &scoreapi.Score{
				Lesson:      lesson,
				FirstScore:  floatPointer(2.5),
				SecondScore: floatPointer(1.5),
			}

			step2Score2 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 2, // score2
							ScoreValue: events.ScoreValue{
								Value:     1.5,
								IsAbsent:  false,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     0,
							IsAbsent:  false,
							IsDeleted: true,
						},
					},
				},
			}

			composer.SavePreviousScore(step2Score2)

			step2ActualPreviousScore := composer.Compose(step2Score2, step2CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step2ActualPreviousScore)
			/** End step2 */

			/** Start step3 */
			step3CurrentScore := &scoreapi.Score{
				Lesson: lesson,
			}

			step3RemoveScore1 := &events.ScoreChangedEvent{
				ScoreHeader: events.ScoreHeader{
					StudentId:    123,
					LessonId:     uint(lesson.Id),
					DisciplineId: 234,
					Year:         2028,
					Semester:     1,
					SyncedAt:     updatedAt.Add(time.Second * 3),
				},
				Parts: []events.ScorePartChange{
					{
						ScorePart: events.ScorePart{
							Id:         112233,
							LessonPart: 1, // score1
							ScoreValue: events.ScoreValue{
								Value:     0,
								IsAbsent:  true,
								IsDeleted: false,
							},
							UpdatedAt: updatedAt,
						},
						Previous: events.ScoreValue{
							Value:     step1Score1.Parts[0].Value,
							IsAbsent:  false,
							IsDeleted: false,
						},
					},
				},
			}

			composer.SavePreviousScore(step3RemoveScore1)

			step3ActualPreviousScore := composer.Compose(step3RemoveScore1, step3CurrentScore)
			assert.Equal(t, expectedPreviousScore, *step3ActualPreviousScore)
			/** End step3 */
		})

	})
}
