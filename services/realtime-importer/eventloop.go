package main

import (
	"context"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"io"
	"os/signal"
	"syscall"
)

type EventLoop struct {
	out                    io.Writer
	fetcher                EventFetcherInterface
	deleter                EventDeleterInterface
	createdLessonsImporter CreatedLessonsImporterInterface
	editedLessonsImporter  EditedLessonsImporterInterface
	updatedScoresImporter  UpdatedScoresImporterInterface
	deletedScoresImporter  DeletedScoresImporterInterface
	currentYearWatcher     CurrentYearWatcherInterface
}

func (eventLoop *EventLoop) execute() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer stop()

	go eventLoop.deleter.Execute(ctx)
	go eventLoop.currentYearWatcher.Execute(ctx)
	go eventLoop.createdLessonsImporter.Execute(ctx)
	go eventLoop.editedLessonsImporter.Execute(ctx)
	go eventLoop.updatedScoresImporter.Execute(ctx)
	go eventLoop.deletedScoresImporter.Execute(ctx)

	go eventLoop.dispatchConfirmedEvent(ctx)
	eventLoop.dispatchIncomingEvent(ctx)
}

func (eventLoop *EventLoop) dispatchIncomingEvent(ctx context.Context) {
	var lessonDeletedEvent dekanatevents.LessonDeletedEvent
	var lessonEditEvent dekanatevents.LessonEditEvent

	for ctx.Err() == nil {
		event := eventLoop.fetcher.Fetch(ctx)
		if event != nil {
			fmt.Fprintf(eventLoop.out, "[%s] Receive event %T \n", t(), event)
		}

		switch event.(type) {
		case dekanatevents.ScoreEditEvent:
			eventLoop.updatedScoresImporter.AddEvent(event.(dekanatevents.ScoreEditEvent))

		case dekanatevents.LessonCreateEvent:
			eventLoop.createdLessonsImporter.AddEvent(event.(dekanatevents.LessonCreateEvent))

		case dekanatevents.LessonEditEvent:
			eventLoop.editedLessonsImporter.AddEvent(event.(dekanatevents.LessonEditEvent))

		case dekanatevents.LessonDeletedEvent:
			lessonDeletedEvent = event.(dekanatevents.LessonDeletedEvent)
			eventLoop.deletedScoresImporter.AddEvent(lessonDeletedEvent)

			lessonEditEvent = dekanatevents.LessonEditEvent{
				CommonEventData: lessonDeletedEvent.CommonEventData,
				IsDeleted:       true,
			}
			lessonEditEvent.ReceiptHandle = nil
			eventLoop.editedLessonsImporter.AddEvent(lessonEditEvent)

		}
	}
}

func (eventLoop *EventLoop) dispatchConfirmedEvent(ctx context.Context) {
	var event interface{}
	for {
		select {
		case event = <-eventLoop.createdLessonsImporter.GetConfirmed():
		case event = <-eventLoop.updatedScoresImporter.GetConfirmed():
		case event = <-eventLoop.editedLessonsImporter.GetConfirmed():
		case event = <-eventLoop.deletedScoresImporter.GetConfirmed():
		case <-ctx.Done():
			return
		}

		eventLoop.deleter.Delete(event)
	}
}
