package events

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestScoreEvent_JSON(t *testing.T) {
	updatedAt := time.Date(2026, 12, 6, 3, 59, 27, 643000000, time.UTC)
	syncedAt := time.Date(2026, 12, 6, 4, 0, 0, 0, time.UTC)
	header := ScoreHeader{
		StudentId: 119905, LessonId: 2616031, DisciplineId: 2700,
		Year: 2026, Semester: 1, SyncedAt: syncedAt, ScoreSource: Realtime,
	}

	t.Run("grouped event survives a round trip", func(t *testing.T) {
		event := ScoreEvent{
			ScoreHeader: header,
			Parts: []ScorePart{
				{Id: 1, LessonPart: 1, ScoreValue: ScoreValue{IsAbsent: true}, UpdatedAt: updatedAt},
				{Id: 2, LessonPart: 2, ScoreValue: ScoreValue{Value: 4.5}, UpdatedAt: updatedAt},
			},
		}
		payload, err := json.Marshal(event)
		assert.NoError(t, err)

		var decoded ScoreEvent
		assert.NoError(t, json.Unmarshal(payload, &decoded))
		assert.Equal(t, event, decoded)
	})

	t.Run("legacy one-half event becomes one part", func(t *testing.T) {
		// the payload of the ScoreEvent before the halves were grouped
		legacy := `{"Id":17,"StudentId":119905,"LessonId":2616031,"LessonPart":2,"DisciplineId":2700,"Year":2026,` +
			`"Semester":1,"Value":3.5,"IsAbsent":false,"IsDeleted":true,` +
			`"UpdatedAt":"2026-12-06T03:59:27.643Z","SyncedAt":"2026-12-06T04:00:00Z","ScoreSource":1}`

		var decoded ScoreEvent
		assert.NoError(t, json.Unmarshal([]byte(legacy), &decoded))
		assert.Equal(t, ScoreEvent{
			ScoreHeader: header,
			Parts: []ScorePart{
				{Id: 17, LessonPart: 2, ScoreValue: ScoreValue{Value: 3.5, IsDeleted: true}, UpdatedAt: updatedAt},
			},
		}, decoded)
	})

	t.Run("event without a lesson part has no parts", func(t *testing.T) {
		var decoded ScoreEvent
		assert.NoError(t, json.Unmarshal([]byte(`{"StudentId":1,"LessonId":2}`), &decoded))
		assert.Nil(t, decoded.Parts)
	})

	t.Run("broken payload is an error", func(t *testing.T) {
		var decoded ScoreEvent
		assert.Error(t, json.Unmarshal([]byte(`{"StudentId":"one"}`), &decoded))
	})
}

func TestScoreEvent_GetPart(t *testing.T) {
	event := ScoreEvent{Parts: []ScorePart{{Id: 2, LessonPart: 2}}}

	assert.Nil(t, event.GetPart(1))
	assert.Equal(t, &event.Parts[0], event.GetPart(2))
}
