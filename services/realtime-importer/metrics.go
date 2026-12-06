package main

import (
	"github.com/VictoriaMetrics/metrics"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
)

var (
	incomingLessonCreateTotal  = metrics.NewCounter(`incoming_realtime_events_total{type="lesson_create"}`)
	incomingLessonEditTotal    = metrics.NewCounter(`incoming_realtime_events_total{type="lesson_edit"}`)
	incomingLessonDeletedTotal = metrics.NewCounter(`incoming_realtime_events_total{type="lesson_deleted"}`)
	incomingScoreEditTotal     = metrics.NewCounter(`incoming_realtime_events_total{type="score_edit"}`)

	// A held group waits for its other half (see "Holding a cut group" in updatedScoresImporter.go) and ends either way:
	// completed when the other half came, released when it did not. So their sum counts the groups held.
	heldScoreGroupsCompletedTotal = metrics.NewCounter(`held_score_groups_total{result="completed"}`)
	heldScoreGroupsReleasedTotal  = metrics.NewCounter(`held_score_groups_total{result="released"}`)
)

func trackEventMetrics(event interface{}) {
	switch event.(type) {

	case dekanatevents.ScoreEditEvent, *dekanatevents.ScoreEditEvent:
		incomingScoreEditTotal.Inc()

	case dekanatevents.LessonCreateEvent, *dekanatevents.LessonCreateEvent:
		incomingLessonCreateTotal.Inc()

	case dekanatevents.LessonEditEvent, *dekanatevents.LessonEditEvent:
		incomingLessonEditTotal.Inc()

	case dekanatevents.LessonDeletedEvent, *dekanatevents.LessonDeletedEvent:
		incomingLessonDeletedTotal.Inc()
	}
}
