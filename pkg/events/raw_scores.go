package events

import (
	"encoding/json"
	"time"
)

const ScoreEventName = "ScoreEvent"

// ScoreEvent is one student's score for one lesson (пара), as one read of T_EV_9 returned it.
//
// A lesson has two halves (півпари), and T_EV_9 keeps each half in its own row.
// The importers read T_EV_9 ordered by ID_OBJ, XI_2, XI_4 (UNQ1_T_EV_9), which puts both halves
// of one student's lesson in adjacent rows, and fold those rows into one event (see ScoreEventFolder).
// So an event carries every half of the (student, lesson) that the read saw: the halves one form save wrote
// arrive together, and the consumers need not wait for a second half that may never come.
type ScoreEvent struct {
	ScoreHeader

	// Parts are the halves the read returned: one or two, ordered by LessonPart, each LessonPart at most once.
	Parts []ScorePart
}

// ScoreHeader is what the halves of one student's lesson score share:
// whose score, for which lesson, and the read that produced it.
type ScoreHeader struct {
	StudentId    uint
	LessonId     uint
	DisciplineId uint
	Year         int
	Semester     uint8

	SyncedAt time.Time
	ScoreSource
}

// ScorePart is one half of a lesson: one row of T_EV_9.
type ScorePart struct {
	// Id is T_EV_9.ID of the half's row.
	Id         uint
	LessonPart uint8
	ScoreValue
	UpdatedAt time.Time
}

type ScoreValue struct {
	Value     float32
	IsAbsent  bool
	IsDeleted bool
}

// GetPart returns the half with the given LessonPart, or nil when the event does not carry it.
func (event *ScoreEvent) GetPart(lessonPart uint8) *ScorePart {
	for i := range event.Parts {
		if event.Parts[i].LessonPart == lessonPart {
			return &event.Parts[i]
		}
	}
	return nil
}

// UnmarshalJSON reads both the grouped event and the legacy one-half event that Kafka may still hold
// from before the halves were grouped: there the half's fields sit at the top level, next to the header.
func (event *ScoreEvent) UnmarshalJSON(data []byte) error {
	type plain ScoreEvent
	err := json.Unmarshal(data, (*plain)(event))
	if err == nil && event.Parts == nil {
		var legacyPart ScorePart
		err = json.Unmarshal(data, &legacyPart)
		if err == nil && legacyPart.LessonPart != 0 {
			event.Parts = []ScorePart{legacyPart}
		}
	}
	return err
}
