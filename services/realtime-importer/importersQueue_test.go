package main

import (
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/VictoriaMetrics/fastcache"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
)

// An event added while Execute is running (as the dispatcher does in production) is not part of the current
// poll's snapshot: it must stay queued and be polled on the next tick instead of being dropped unpolled.
// The database refuses every query, so no event is ever confirmed and each poll writes the fetch error once.
// Run with -race, this also checks AddEvent against Execute for data races.
func TestImportersPollEventAddedWhileRunning(t *testing.T) {
	newFailingDb := func(t *testing.T) *sql.DB {
		db, _, err := sqlmock.New() // no expectations: every transaction fails to begin
		assert.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}

	commonEventData := func(lessonId string) dekanatevents.CommonEventData {
		return dekanatevents.CommonEventData{LessonId: lessonId, DisciplineId: "110", Semester: "1"}
	}

	t.Run("DeletedScoresImporter", func(t *testing.T) {
		out := &syncBuffer{}
		importer := &DeletedScoresImporter{log: logging.NewWithoutTime(out), db: newFailingDb(t), cache: fastcache.New(1)}
		importer.AddEvent(dekanatevents.LessonDeletedEvent{CommonEventData: commonEventData("101")})

		confirmed := runExecute(importer.Execute, importer.GetConfirmed(), func() {
			assert.True(t, out.waitFor(`"msg":"fetch failed"`, 1, nil), out.String())
			importer.AddEvent(dekanatevents.LessonDeletedEvent{CommonEventData: commonEventData("102")})
			assert.True(t, out.waitFor(`"msg":"fetch failed"`, 2, nil), out.String())
		})

		assert.Empty(t, confirmed)
		assert.Contains(t, out.String(), `"msg":"checking deleted scores","group":"regular","lesson_ids":[101]`)
		assert.Contains(t, out.String(), `"msg":"checking deleted scores","group":"regular","lesson_ids":[102]`)
	})

	t.Run("EditedLessonsImporter", func(t *testing.T) {
		out := &syncBuffer{}
		importer := &EditedLessonsImporter{log: logging.NewWithoutTime(out), db: newFailingDb(t), cache: fastcache.New(1)}
		importer.AddEvent(dekanatevents.LessonEditEvent{CommonEventData: commonEventData("101")})

		confirmed := runExecute(importer.Execute, importer.GetConfirmed(), func() {
			assert.True(t, out.waitFor(`"msg":"fetch failed"`, 1, nil), out.String())
			importer.AddEvent(dekanatevents.LessonEditEvent{CommonEventData: commonEventData("102")})
			assert.True(t, out.waitFor(`"msg":"fetch failed"`, 2, nil), out.String())
		})

		assert.Empty(t, confirmed)
		assert.Contains(t, out.String(), `"msg":"checking edited lessons","group":"regular","lesson_ids":[101]`)
		assert.Contains(t, out.String(), `"msg":"checking edited lessons","group":"regular","lesson_ids":[102]`)
	})
}
