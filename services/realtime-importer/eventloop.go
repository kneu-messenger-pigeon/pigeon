package main

import (
	"context"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/supervisor"
	"io"
	"log/slog"
	"sync"
)

type EventLoop struct {
	log                    *slog.Logger
	fetcher                EventFetcherInterface
	deleter                EventDeleterInterface
	createdLessonsImporter CreatedLessonsImporterInterface
	editedLessonsImporter  EditedLessonsImporterInterface
	updatedScoresImporter  UpdatedScoresImporterInterface
	deletedScoresImporter  DeletedScoresImporterInterface
	currentYearWatcher     CurrentYearWatcherInterface
	// kafkaClients are closed once the loops have stopped
	kafkaClients []io.Closer
}

// execute runs the loops of the importer through the supervisor until ctx is done or one of them stops,
// which stops the others: then the supervisor waits for them for 30 seconds at most.
//
// The fetch loop stops at once. Each importer finishes the poll in progress: its events reach Kafka,
// then its state file, and it confirms those of its SQS events that the poll satisfied. The confirmed
// events are deleted from SQS until the fetch loop and all the importers have stopped.
func (eventLoop *EventLoop) execute(ctx context.Context) error {
	// the confirmers hand over events to delete: the importers confirm them, also from AddEvent of the fetch
	// loop, and the fetch loop hands the deleter the messages it cannot decode
	var confirmers sync.WaitGroup
	confirmer := func(execute func(context.Context)) func(context.Context) error {
		confirmers.Add(1)
		return func(ctx context.Context) error {
			defer confirmers.Done()
			execute(ctx)
			return nil
		}
	}

	return supervisor.Run(ctx, eventLoop.log, []supervisor.Component{
		{Name: "current year watcher", Run: func(ctx context.Context) error {
			eventLoop.currentYearWatcher.Execute(ctx)
			return nil
		}},
		{Name: "fetcher", Run: confirmer(eventLoop.dispatchIncomingEvent)},
		{Name: "created lessons importer", Run: confirmer(eventLoop.createdLessonsImporter.Execute)},
		{Name: "edited lessons importer", Run: confirmer(eventLoop.editedLessonsImporter.Execute)},
		{Name: "updated scores importer", Run: confirmer(eventLoop.updatedScoresImporter.Execute)},
		{Name: "deleted scores importer", Run: confirmer(eventLoop.deletedScoresImporter.Execute)},
		{Name: "deleter", Run: func(context.Context) error {
			eventLoop.deleteConfirmedEvents(&confirmers)
			return nil
		}},
	})
}

// deleteConfirmedEvents deletes from SQS the events that the importers confirm, until the confirmers
// have all stopped: none of them is left waiting to hand over a confirmation, and none is lost.
func (eventLoop *EventLoop) deleteConfirmedEvents(confirmers *sync.WaitGroup) {
	// the deleter stops after the dispatcher, which hands it the confirmed events
	deleterCtx, stopDeleter := context.WithCancel(context.Background())
	deleterStopped := make(chan struct{})
	go func() {
		defer close(deleterStopped)
		eventLoop.deleter.Execute(deleterCtx)
	}()

	confirmersCtx, confirmersStopped := context.WithCancel(context.Background())
	go func() {
		confirmers.Wait()
		confirmersStopped()
	}()
	eventLoop.dispatchConfirmedEvent(confirmersCtx)

	stopDeleter()
	<-deleterStopped
}

// close closes the Kafka clients, once execute has returned.
func (eventLoop *EventLoop) close() {
	for _, client := range eventLoop.kafkaClients {
		_ = client.Close()
	}
}

func (eventLoop *EventLoop) dispatchIncomingEvent(ctx context.Context) {
	var lessonDeletedEvent dekanatevents.LessonDeletedEvent
	var lessonEditEvent dekanatevents.LessonEditEvent

	for ctx.Err() == nil {
		event := eventLoop.fetcher.Fetch(ctx)
		if event != nil {
			eventLoop.log.Debug("event received", "component", "fetcher", "event", fmt.Sprintf("%T", event))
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
