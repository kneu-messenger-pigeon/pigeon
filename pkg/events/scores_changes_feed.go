package events

import (
	"encoding/binary"
	"encoding/json"
)

const ScoreChangedEventName = "ScoreChangedEvent"

// ScoreChangedEvent reports how one student's score for one lesson changed in the stored projection.
// It has the granularity of its message key, (lesson, student): one event carries every half of the lesson
// that one ScoreEvent changed, so both halves of one form save come in one event.
type ScoreChangedEvent struct {
	ScoreHeader

	// Parts are the halves whose stored state changed: one or two, ordered by LessonPart.
	// A half the ScoreEvent carried but that matched the stored state is not here.
	Parts []ScorePartChange
}

// ScorePartChange is one changed half: its new state and the stored state it replaced.
// Previous is what makes repeated and overlapping reads safe: the feed reports a state transition,
// not the arrival of an event.
type ScorePartChange struct {
	ScorePart
	Previous ScoreValue
}

func (event *ScoreChangedEvent) GetMessageKey() []byte {
	bs := make([]byte, 4)
	binary.LittleEndian.PutUint32(bs, uint32(event.LessonId))
	bs = binary.LittleEndian.AppendUint32(bs, uint32(event.StudentId))

	return buildEventMessageKey(ScoreChangedEventName, bs)
}

// GetPart returns the change of the half with the given LessonPart, or nil when that half did not change.
func (event *ScoreChangedEvent) GetPart(lessonPart uint8) *ScorePartChange {
	for i := range event.Parts {
		if event.Parts[i].LessonPart == lessonPart {
			return &event.Parts[i]
		}
	}
	return nil
}

// UnmarshalJSON reads both the grouped event and the legacy one-half event that Kafka may still hold
// from before the halves were grouped: there the half's fields and Previous sit at the top level, next to the header.
func (event *ScoreChangedEvent) UnmarshalJSON(data []byte) error {
	type plain ScoreChangedEvent
	err := json.Unmarshal(data, (*plain)(event))
	if err == nil && event.Parts == nil {
		var legacyPart ScorePartChange
		err = json.Unmarshal(data, &legacyPart)
		if err == nil && legacyPart.LessonPart != 0 {
			event.Parts = []ScorePartChange{legacyPart}
		}
	}
	return err
}
