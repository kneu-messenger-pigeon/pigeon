package dekanatevents

import (
	"github.com/go-viper/mapstructure/v2"
	"regexp"
	"strconv"
)

type ScoreEditEvent struct {
	CommonEventData
	// n = 4 and have keys "^st[0-9]+_(1|2)_[0-9]+$" st119906_2-2616031
	Date   string `mapstructure:"d2"`
	Scores map[int]map[uint8]string
	/* map from form:
	st119905_1-2616031:
	st119905_2-2616031: нб/нп
	st119906_1-2616031:
	st119909_1-2616031:	6
	st119909_2-2616031:
	st119910_1-2616031:
	st119910_2-2616031:
	*/

	// PreviousScores holds, for each score field the teacher changed, the value it had when the form opened:
	// studentId → lessonHalf → previous value. It is nil when the capture script did not say what changed.
	// Scores alone cannot say it: the form holds every field, the unchanged ones too,
	// and Dekanat writes a row to T_EV_9 only for a changed one.
	//
	// It comes from the browser, and anyone can forge it, so it may only decide how long the importer waits
	// for the halves of a lesson to be written. The values stored and notified always come from Firebird:
	// taking them from here would save a query, and it would move the trust boundary into the browser.
	PreviousScores map[int]map[uint8]string `mapstructure:"-"`
}

var StudentScoreFieldRegexp = regexp.MustCompile("^st([0-9]+)_(1|2)-[0-9]+$")

func createScoreEditEvent(form Form, eventData *CommonEventData, previousValues PreviousValues) (event ScoreEditEvent, err error) {
	err = mapstructure.Decode(form, &event)
	event.CommonEventData = *eventData
	event.Scores = make(map[int]map[uint8]string)

	if err == nil {
		event.Scores = parseScoreFields(form)
		if previousValues != nil {
			event.PreviousScores = parseScoreFields(Form(previousValues))
		}
	}
	return
}

// parseScoreFields picks the score fields out of a form: studentId → lessonHalf → value.
func parseScoreFields(form Form) map[int]map[uint8]string {
	var matches []string
	var studentId int
	var lessonHalf uint64
	var hasKey bool

	scores := make(map[int]map[uint8]string)
	for key, value := range form {
		matches = StudentScoreFieldRegexp.FindStringSubmatch(key)
		if len(matches) >= 3 {
			studentId, _ = strconv.Atoi(matches[1])
			lessonHalf, _ = strconv.ParseUint(matches[2], 10, 8)

			if _, hasKey = scores[studentId]; !hasKey {
				scores[studentId] = make(map[uint8]string)
			}
			scores[studentId][uint8(lessonHalf)] = value
		}
	}
	return scores
}

// IsScoreChangeKnown reports whether the event says which score fields the teacher changed.
func (event *ScoreEditEvent) IsScoreChangeKnown() bool {
	return event.PreviousScores != nil
}

// IsScoreChanged reports whether the teacher changed the score of the student for the lesson half.
// It is false when the event does not say what changed (see IsScoreChangeKnown).
func (event *ScoreEditEvent) IsScoreChanged(studentId int, lessonHalf uint8) bool {
	_, changed := event.PreviousScores[studentId][lessonHalf]
	return changed
}

func (event *ScoreEditEvent) ToMessage() *Message {
	message := EventToMessage(event)
	message.Form["n"] = strconv.Itoa(ScoreEditFormActionNumber)

	for studentId, scores := range event.Scores {
		for lessonHalf, score := range scores {
			message.Form[event.scoreFieldName(studentId, lessonHalf)] = score
		}
	}

	if event.PreviousScores != nil {
		message.FormPreviousValues = PreviousValues{}
		for studentId, scores := range event.PreviousScores {
			for lessonHalf, score := range scores {
				message.FormPreviousValues[event.scoreFieldName(studentId, lessonHalf)] = score
			}
		}
	}
	return message
}

func (event *ScoreEditEvent) scoreFieldName(studentId int, lessonHalf uint8) string {
	return "st" + strconv.Itoa(studentId) + "_" + strconv.Itoa(int(lessonHalf)) + "-" + event.LessonId
}
