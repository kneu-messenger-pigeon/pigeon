package events

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestScoreChangedEvent_GetMessageKey(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		event := ScoreChangedEvent{
			ScoreHeader: ScoreHeader{
				LessonId:  123,
				StudentId: 1,
			},
		}

		event2 := ScoreChangedEvent{
			ScoreHeader: ScoreHeader{
				LessonId:  222,
				StudentId: 12,
			},
		}

		key := event.GetMessageKey()
		if GetEventName(key) != ScoreChangedEventName {
			t.Fatalf(`Wrong event name %s is not of %s`, key, ScoreChangedEventName)
		}

		if bytes.Equal(key, event2.GetMessageKey()) {
			t.Fatalf(`Two message generates same key %s == %s`, key, event2.GetMessageKey())
		}
	})

	t.Run("does not depend on the parts", func(t *testing.T) {
		event := ScoreChangedEvent{
			ScoreHeader: ScoreHeader{LessonId: 123, StudentId: 1},
			Parts:       []ScorePartChange{{ScorePart: ScorePart{LessonPart: 1}}},
		}
		event2 := ScoreChangedEvent{
			ScoreHeader: ScoreHeader{LessonId: 123, StudentId: 1},
			Parts:       []ScorePartChange{{ScorePart: ScorePart{LessonPart: 2}}},
		}

		assert.Equal(t, event.GetMessageKey(), event2.GetMessageKey())
	})
}

func TestScoreChangedEvent_JSON(t *testing.T) {
	updatedAt := time.Date(2026, 12, 6, 3, 59, 27, 643000000, time.UTC)
	syncedAt := time.Date(2026, 12, 6, 4, 0, 0, 0, time.UTC)
	header := ScoreHeader{
		StudentId: 119905, LessonId: 2616031, DisciplineId: 2700,
		Year: 2026, Semester: 1, SyncedAt: syncedAt, ScoreSource: Secondary,
	}

	t.Run("grouped event survives a round trip", func(t *testing.T) {
		event := ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []ScorePartChange{
				{
					ScorePart: ScorePart{Id: 1, LessonPart: 1, ScoreValue: ScoreValue{Value: 5}, UpdatedAt: updatedAt},
					Previous:  ScoreValue{IsDeleted: true},
				},
				{
					ScorePart: ScorePart{Id: 2, LessonPart: 2, ScoreValue: ScoreValue{IsAbsent: true}, UpdatedAt: updatedAt},
					Previous:  ScoreValue{Value: 2},
				},
			},
		}
		payload, err := json.Marshal(event)
		assert.NoError(t, err)

		var decoded ScoreChangedEvent
		assert.NoError(t, json.Unmarshal(payload, &decoded))
		assert.Equal(t, event, decoded)
	})

	t.Run("legacy one-half event becomes one part", func(t *testing.T) {
		// the payload of the ScoreChangedEvent before the halves were grouped
		legacy := `{"Id":17,"StudentId":119905,"LessonId":2616031,"LessonPart":1,"DisciplineId":2700,"Year":2026,` +
			`"Semester":1,"Value":3.5,"IsAbsent":false,"IsDeleted":false,` +
			`"UpdatedAt":"2026-12-06T03:59:27.643Z","SyncedAt":"2026-12-06T04:00:00Z","ScoreSource":2,` +
			`"Previous":{"Value":0,"IsAbsent":true,"IsDeleted":false}}`

		var decoded ScoreChangedEvent
		assert.NoError(t, json.Unmarshal([]byte(legacy), &decoded))
		assert.Equal(t, ScoreChangedEvent{
			ScoreHeader: header,
			Parts: []ScorePartChange{
				{
					ScorePart: ScorePart{Id: 17, LessonPart: 1, ScoreValue: ScoreValue{Value: 3.5}, UpdatedAt: updatedAt},
					Previous:  ScoreValue{IsAbsent: true},
				},
			},
		}, decoded)
	})

	t.Run("event without a lesson part has no parts", func(t *testing.T) {
		var decoded ScoreChangedEvent
		assert.NoError(t, json.Unmarshal([]byte(`{"StudentId":1,"LessonId":2}`), &decoded))
		assert.Nil(t, decoded.Parts)
	})

	t.Run("broken payload is an error", func(t *testing.T) {
		var decoded ScoreChangedEvent
		assert.Error(t, json.Unmarshal([]byte(`{"Parts":"none"}`), &decoded))
	})
}

func TestScoreChangedEvent_GetPart(t *testing.T) {
	event := ScoreChangedEvent{Parts: []ScorePartChange{{ScorePart: ScorePart{LessonPart: 1}}}}

	assert.Equal(t, &event.Parts[0], event.GetPart(1))
	assert.Nil(t, event.GetPart(2))
}
