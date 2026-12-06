package main

import (
	"context"
	"fmt"
	"github.com/chromedp/chromedp"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/stretchr/testify/assert"
	"strconv"
	"testing"
	"time"
)

func TestTest3EditScore(t *testing.T) {
	fmt.Println("TestTest3EditScore")
	defer printTestResult(t, "TestTest3EditScore")

	err := chooseDiscipline()
	if !assert.NoError(t, err, "Failed to choose discipline") {
		return
	}

	err = openLessonPopup(teacherSession.LessonDate)
	makeScreenshot("lesson_popup")
	if !assert.NoError(t, err, "Failed to wait for lesson popup") {
		return
	}

	editScoreSelector := `//*[contains(@class, "modal-content")]//a[contains(text(), "оцінок")][contains(text(), "студент")]`

	ctx, cancel := context.WithTimeout(chromeCtx, time.Second*10)
	defer cancel()

	err = chromedp.Do(ctx,
		chromedp.Click(editScoreSelector),
		chromedp.WaitVisible(`//body`),
	)

	makeScreenshot("edit_score_form")
	verifyLessonOrScoreForm(t)

	scoreInputSelector := `(//input[starts-with(@name, 'st')])[2]`

	// The capture script sends the value each changed field had when the form opened,
	// so the test reads it before the edit. The edit must really change the field:
	// the script sends nothing for a field that keeps its value.
	var previousScore string
	readInputCtx, readInputCancel := context.WithTimeout(ctx, time.Millisecond*500)
	scoreInputNameAttr, err := chromedp.Run(readInputCtx, chromedp.AttributeValue(scoreInputSelector, "name"))
	if err == nil {
		previousScore, err = chromedp.Run(readInputCtx, chromedp.Value(scoreInputSelector))
	}
	readInputCancel()
	scoreInputName := scoreInputNameAttr.Value
	if !assert.NoError(t, err, "Failed to read the score input") {
		return
	}

	scoreFieldMatches := dekanatevents.StudentScoreFieldRegexp.FindStringSubmatch(scoreInputName)
	if !assert.Len(t, scoreFieldMatches, 3, "Wrong score input name: %q", scoreInputName) {
		return
	}
	studentId, _ := strconv.Atoi(scoreFieldMatches[1])
	parsedLessonHalf, _ := strconv.ParseUint(scoreFieldMatches[2], 10, 8)
	lessonHalf := uint8(parsedLessonHalf)

	newScore := "5.5"
	if previousScore == newScore {
		newScore = "4.5"
	}

	inputTypeCtx, inputTypeCancel := context.WithTimeout(ctx, time.Millisecond*500)
	err = chromedp.Do(inputTypeCtx, chromedp.SetValue(scoreInputSelector, newScore))
	inputTypeCancel()
	assert.NoError(t, err, "Failed to set the score")

	if t.Failed() {
		return
	}

	dekanatReverseProxy.ClearBlockedRequests()
	dekanatReverseProxy.SwitchOffline()
	defer dekanatReverseProxy.SwitchOnline()

	err = chromedp.Do(ctx,
		chromedp.Click(`//button[contains(text(), "Зберегти")][1]`),
		chromedp.WaitVisible(`//body`),
	)
	assert.NoError(t, err, "Failed to click on 'Зберегти' button")

	// assert
	expectBlockedPage(t)
	assert.Equal(t, 1, len(dekanatReverseProxy.BlockedRequests), "Wrong number of blocked requests")

	event := realtimeQueue.Fetch(time.Second * 15)

	assert.NotNil(t, event, "Event not found")
	assert.IsType(t, dekanatevents.ScoreEditEvent{}, event, "Wrong event type")

	scoreEditEvent, ok := event.(dekanatevents.ScoreEditEvent)
	if !ok {
		return
	}

	assert.Equal(t, teacherSession.IsCustomGroup, scoreEditEvent.IsCustomGroup())
	assert.True(t, scoreEditEvent.HasChanges)

	assert.Equal(t, teacherSession.DisciplineId, scoreEditEvent.GetDisciplineId(), "Wrong group id")
	assert.Equal(t, teacherSession.Semester, scoreEditEvent.GetSemester(), "Wrong semester")
	assert.Equal(t, teacherSession.LessonId, scoreEditEvent.GetLessonId(), "Wrong semester")

	expectedLessonDate := teacherSession.LessonDate.Format("02.01.2006")
	assert.Equal(t, expectedLessonDate, scoreEditEvent.Date, "Wrong date")

	// Only the edited score changed, so it is the only one the event has a previous value for.
	assert.True(t, scoreEditEvent.IsScoreChangeKnown(), "The event does not say which scores changed")
	assert.Equal(
		t, map[int]map[uint8]string{studentId: {lessonHalf: previousScore}}, scoreEditEvent.PreviousScores,
		"Wrong previous scores",
	)
	assert.Equal(t, newScore, scoreEditEvent.Scores[studentId][lessonHalf], "Wrong score")

	realtimeQueue.AssertNoOtherEvents(t)

}
