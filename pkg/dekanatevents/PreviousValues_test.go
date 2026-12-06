package dekanatevents

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

const ScoreEditEventWithPreviousValuesMessageJSON = `{
	"timestamp": 1673000000,
	"ip": "127.0.0.1",
	"referer": "http://example.com",
	"formHasChanges": true,
	"form": %s,
	"formPreviousValues": %s
}`

func transformScoreEditMessageJson(t *testing.T, previousValuesJSON string) ScoreEditEvent {
	messageJson := fmt.Sprintf(ScoreEditEventWithPreviousValuesMessageJSON, ScoreEditEventFormJSON, previousValuesJSON)

	message, err := CreateMessage(&messageJson, &testReceiptHandle)
	assert.NoError(t, err)

	event, err := message.ToEvent()
	assert.NoError(t, err)
	assert.IsType(t, ScoreEditEvent{}, event)

	scoreEditEvent, _ := event.(ScoreEditEvent)
	return scoreEditEvent
}

func TestScoreEditEvent_PreviousScores(t *testing.T) {
	t.Run("score fields of the previous values", func(t *testing.T) {
		event := transformScoreEditMessageJson(t, `{
			"st110044_1-999999": "",
			"st110054_1-999999": "5",
			"st110054_2-999999": "нб/нп",
			"d2": "17.12.2022"
		}`)

		assert.Equal(t, map[int]map[uint8]string{
			110044: {1: ""},
			110054: {1: "5", 2: "нб/нп"},
		}, event.PreviousScores)
		assert.True(t, event.IsScoreChangeKnown())
		assert.True(t, event.IsScoreChanged(110044, 1))
		assert.False(t, event.IsScoreChanged(110044, 2))
		assert.True(t, event.IsScoreChanged(110054, 2))
		assert.False(t, event.IsScoreChanged(110030, 1))

		// the previous values never change what the form says
		assert.Equal(t, "-11", event.Scores[110044][1])
		assert.Equal(t, "18.12.2022", event.Date)
	})

	t.Run("no field changed", func(t *testing.T) {
		event := transformScoreEditMessageJson(t, `{}`)

		assert.NotNil(t, event.PreviousScores)
		assert.Empty(t, event.PreviousScores)
		assert.True(t, event.IsScoreChangeKnown())
		assert.False(t, event.IsScoreChanged(110044, 1))
	})

	t.Run("not sent", func(t *testing.T) {
		event := transformMessageJsonToEvent(t, ScoreEditEventFormJSON).(ScoreEditEvent)

		assert.Nil(t, event.PreviousScores)
		assert.False(t, event.IsScoreChangeKnown())
		assert.False(t, event.IsScoreChanged(110044, 1))
	})

	for name, previousValuesJSON := range map[string]string{
		"null":             `null`,
		"not an object":    `["st110044_1-999999"]`,
		"a value not text": `{"st110044_1-999999": 5}`,
		"a string":         `"st110044_1-999999"`,
	} {
		t.Run("malformed previous values are ignored: "+name, func(t *testing.T) {
			event := transformScoreEditMessageJson(t, previousValuesJSON)

			assert.Nil(t, event.PreviousScores)
			assert.False(t, event.IsScoreChangeKnown())
			assert.Equal(t, "-11", event.Scores[110044][1])
		})
	}
}

func TestScoreEditEvent_ToMessage_PreviousScores(t *testing.T) {
	newEvent := func(previousScores map[int]map[uint8]string) ScoreEditEvent {
		return ScoreEditEvent{
			CommonEventData: CommonEventData{
				Timestamp:    1673000000,
				SessionId:    "99FED80A-2E33-40CB-9CEF-01E25B5AA66B",
				LessonId:     "999999",
				DisciplineId: "188619",
				Semester:     "0",
			},
			Date: "18.12.2022",
			Scores: map[int]map[uint8]string{
				110044: {1: "-11", 2: "4"},
				110054: {1: "нб/нп", 2: ""},
			},
			PreviousScores: previousScores,
		}
	}

	t.Run("changed fields", func(t *testing.T) {
		event := newEvent(map[int]map[uint8]string{
			110044: {2: ""},
			110054: {1: "3"},
		})
		message := event.ToMessage()

		assert.Equal(t, PreviousValues{
			"st110044_2-999999": "",
			"st110054_1-999999": "3",
		}, message.FormPreviousValues)
		ExecuteTestMessageToEvent(t, event, message)
	})

	t.Run("no field changed", func(t *testing.T) {
		event := newEvent(map[int]map[uint8]string{})
		message := event.ToMessage()

		assert.Equal(t, PreviousValues{}, message.FormPreviousValues)
		ExecuteTestMessageToEvent(t, event, message)
	})

	t.Run("not known", func(t *testing.T) {
		event := newEvent(nil)
		message := event.ToMessage()

		assert.Nil(t, message.FormPreviousValues)
		ExecuteTestMessageToEvent(t, event, message)
	})
}
