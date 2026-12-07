package writer

import (
	"context"
	_ "embed"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
	"strconv"
)

// IsAbsentScoreValue is what the projection stores for an absence; ScoreWriter.lua has its own copy.
const IsAbsentScoreValue = float64(-999999)

const scoreWriterScriptName = "ScoreWriter.lua"

// scoreUnchanged is what ScoreWriter.lua returns for a half that matched the stored state.
const scoreUnchanged = "="

//go:embed ScoreWriter.lua
var scoreWriterScriptSource string

var scoreWriterScript = redis.NewScript(scoreWriterScriptSource)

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

func (writer *ScoreWriter) write(s any) error {
	event := s.(*events.ScoreEvent)
	if len(event.Parts) == 0 {
		// A legacy one-half payload without LessonPart has no half to store.
		return nil
	}

	keys := []string{
		fmt.Sprintf("%d:%d:scores:%d:%d", event.Year, event.Semester, event.StudentId, event.DisciplineId),
		fmt.Sprintf("%d:%d:totals:%d", event.Year, event.Semester, event.DisciplineId),
		fmt.Sprintf("%d:discipline_semester_updated_at:%d", event.Year, event.DisciplineId),
		fmt.Sprintf("%d:%d:student_disciplines:%d", event.Year, event.Semester, event.StudentId),
	}

	args := make([]any, 0, 3+3*len(event.Parts))
	args = append(args, event.StudentId, event.DisciplineId, event.Semester)
	for _, part := range event.Parts {
		args = append(args, getScoreLessonKey(event.LessonId, part.LessonPart), makeScoreStorageArg(part.ScoreValue), part.UpdatedAt.Unix())
	}

	// The script compares and writes all halves of the event in one round trip, atomically:
	// no other writer changes the student's scores between its read and its write, so there is nothing to retry.
	storedValues, err := scoreWriterScript.Run(context.Background(), writer.redis, keys, args...).StringSlice()
	if err == nil && len(storedValues) != len(event.Parts) {
		err = fmt.Errorf("%s returned %d values for %d halves", scoreWriterScriptName, len(storedValues), len(event.Parts))
	}
	if err != nil {
		return err
	}

	// One change event per (student, lesson), the granularity of the feed's message key:
	// the halves that this event changed, in the order of event.Parts, that is by LessonPart.
	var changes []events.ScorePartChange
	for i, storedValue := range storedValues {
		if storedValue != scoreUnchanged {
			// the script has checked that a stored value is a number; "" means that there was none
			storedFloat, _ := strconv.ParseFloat(storedValue, 64)
			changes = append(changes, events.ScorePartChange{
				ScorePart: event.Parts[i],
				Previous:  makeStoredScoreValue(storedFloat, storedValue == ""),
			})
		}
	}

	if len(changes) != 0 {
		writer.scoresChangesFeedWriter.addToQueue(events.ScoreChangedEvent{
			ScoreHeader: event.ScoreHeader,
			Parts:       changes,
		})
	}
	return nil
}

// getScoreLessonKey is the field of a half in the student's discipline scores hash:
// the projection stays per half, whatever the granularity of the events.
func getScoreLessonKey(lessonId uint, lessonPart uint8) string {
	return fmt.Sprintf("%d:%d", lessonId, lessonPart)
}

// makeScoreStorageArg is the value of a half for ScoreWriter.lua: what the hash stores for it,
// formatted as go-redis formats a float64, or "" when the half is deleted.
func makeScoreStorageArg(score events.ScoreValue) string {
	if score.IsDeleted {
		return ""
	} else if score.IsAbsent {
		return strconv.FormatFloat(IsAbsentScoreValue, 'f', -1, 64)
	} else {
		return strconv.FormatFloat(float64(score.Value), 'f', -1, 64)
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
