package lessons

import (
	"context"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/segmentio/kafka-go"
	"log/slog"
)

type EventLoop struct {
	log          *slog.Logger
	metaEventbus MetaEventbusInterface
	reader       events.ReaderInterface
	importer     ImporterInterface
}

func (eventLoop EventLoop) execute(ctx context.Context) error {
	consumer := kafkaconsumer.Consumer{
		Name:     fmt.Sprintf("%T", eventLoop),
		Log:      eventLoop.log,
		Reader:   eventLoop.reader,
		Handlers: map[string]kafkaconsumer.Handler{events.SecondaryDbLoadedEventName: eventLoop.handle},
	}
	return consumer.Run(ctx)
}

// handle imports the lesson types and the lessons of the date range of the event, then sends
// SecondaryDbLessonProcessedEvent. A value that does not decode is a permanent error; an error of the import
// or of a send is transient: the consumer imports the event again, as a restart did before.
func (eventLoop EventLoop) handle(m kafka.Message) (err error) {
	var event events.SecondaryDbLoadedEvent
	var lessonTypesList []events.LessonType

	if err := kafkaconsumer.DecodeJSON(m, &event); err != nil {
		return err
	}
	eventLoop.log.Info(
		"event received", "event", events.GetEventName(m.Key),
		"from", event.PreviousSecondaryDatabaseDatetime, "to", event.CurrentSecondaryDatabaseDatetime, "year", event.Year,
	)

	lessonTypesList, err = eventLoop.importer.importLessonTypes()
	if err == nil && len(lessonTypesList) > 0 {
		err = eventLoop.metaEventbus.sendLessonTypesList(lessonTypesList, event.Year)
	}

	if err == nil {
		err = eventLoop.importer.execute(
			event.PreviousSecondaryDatabaseDatetime, event.CurrentSecondaryDatabaseDatetime,
			event.Year,
		)
	}

	if err == nil {
		err = eventLoop.metaEventbus.sendSecondaryDbLessonProcessedEventName(event)
	}
	// the consumer logs a failure, with what it does with the event
	if err == nil {
		eventLoop.log.Info("event processed", "event", events.GetEventName(m.Key))
	}
	return err
}
