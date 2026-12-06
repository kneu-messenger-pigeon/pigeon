package main

import (
	"context"
	"fmt"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/stretchr/testify/assert"
	"testing"
	"time"
)

func Test4DeleteLesson(t *testing.T) {
	fmt.Println("Test4DeleteLesson")
	defer printTestResult(t, "Test4DeleteLesson")

	err := chooseDiscipline()
	if !assert.NoError(t, err, "Failed to choose discipline") {
		return
	}

	err = openLessonPopup(teacherSession.LessonDate)
	makeScreenshot("lesson_popup")
	if !assert.NoError(t, err, "Failed to wait for lesson popup") {
		return
	}

	dekanatReverseProxy.ClearBlockedRequests()
	dekanatReverseProxy.SwitchOffline()
	defer dekanatReverseProxy.SwitchOnline()

	deleteLessonSelector := `//*[contains(@class, "modal-content")]//a[contains(text(), "Видалити")][contains(text(), "заняття")]`

	ctx, cancel := context.WithTimeout(chromeCtx, time.Second*10)
	defer cancel()

	listenCtx, listenCancel := context.WithCancel(ctx)
	defer listenCancel()

	// The confirm dialog blocks the click that opens it, so another goroutine accepts it.
	dialogs := chromedp.Events(listenCtx, page.JavascriptDialogOpening)
	go func() {
		for _, errEvent := range dialogs {
			if errEvent != nil {
				return
			}
			_, errDialog := chromedp.Call(ctx, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: true})
			assert.NoError(t, errDialog, "Failed to click on 'Видалити заняття' confirm modal")
			return
		}
	}()

	err = chromedp.Do(ctx, chromedp.Click(deleteLessonSelector))
	assert.NoError(t, err, "Failed to click on 'Видалити заняття' button")

	// assert
	expectBlockedPage(t)
	assert.Equal(t, 1, len(dekanatReverseProxy.BlockedRequests), "Wrong number of blocked requests")

	event := realtimeQueue.Fetch(time.Second * 15)

	assert.NotNil(t, event, "Event not found")
	assert.IsType(t, dekanatevents.LessonDeletedEvent{}, event, "Wrong event type")

	lessonDeletedEvent, ok := event.(dekanatevents.LessonDeletedEvent)
	if !ok {
		return
	}

	assert.True(t, lessonDeletedEvent.HasChanges)
	assert.Equal(t, teacherSession.IsCustomGroup, lessonDeletedEvent.IsCustomGroup())

	assert.Equal(t, teacherSession.DisciplineId, lessonDeletedEvent.GetDisciplineId(), "Wrong group id")

	if teacherSession.IsCustomGroup == false {
		assert.Equal(t, teacherSession.Semester, lessonDeletedEvent.GetSemester(), "Wrong semester")
	}
	assert.Equal(t, teacherSession.LessonId, lessonDeletedEvent.GetLessonId(), "Wrong lesson")

	realtimeQueue.AssertNoOtherEvents(t)

}
