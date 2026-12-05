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
