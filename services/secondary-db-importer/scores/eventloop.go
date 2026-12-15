package scores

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
		Name:   fmt.Sprintf("%T", eventLoop),
		Log:    eventLoop.log,
		Reader: eventLoop.reader,
		Handlers: map[string]kafkaconsumer.Handler{events.SecondaryDbLessonProcessedEventName: func(m kafka.Message) error {
			return eventLoop.handle(ctx, m)
		}},
	}
	return consumer.Run(ctx)
}

// handle imports the scores of the date range of the event, then sends SecondaryDbScoreProcessedEvent.
// A value that does not decode is a permanent error; an error of the import or of the send is transient:
// the consumer imports the event again, as a restart did before. The end of ctx stops the import, which then
// returns ctx.Err(): the consumer leaves the event uncommitted, to import again after the restart.
func (eventLoop EventLoop) handle(ctx context.Context, m kafka.Message) error {
	var event events.SecondaryDbLessonProcessedEvent

	if err := kafkaconsumer.DecodeJSON(m, &event); err != nil {
		return err
	}
	eventLoop.log.Info(
		"event received", "event", events.GetEventName(m.Key),
		"from", event.PreviousSecondaryDatabaseDatetime, "to", event.CurrentSecondaryDatabaseDatetime, "year", event.Year,
	)

	err := eventLoop.importer.execute(
		ctx, event.PreviousSecondaryDatabaseDatetime, event.CurrentSecondaryDatabaseDatetime,
		event.Year,
	)

	if err == nil {
		err = eventLoop.metaEventbus.sendSecondaryDbScoreProcessedEvent(event)
	}
	// the consumer logs a failure, with what it does with the event
	if err == nil {
		eventLoop.log.Info("event processed", "event", events.GetEventName(m.Key))
	}
	return err
}
