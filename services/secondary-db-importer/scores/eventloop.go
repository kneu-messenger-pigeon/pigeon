package scores

import (
	"context"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"io"
)

type EventLoop struct {
	out          io.Writer
	metaEventbus MetaEventbusInterface
	reader       events.ReaderInterface
	importer     ImporterInterface
}

func (eventLoop EventLoop) execute(ctx context.Context) error {
	consumer := kafkaconsumer.Consumer{
		Name:     fmt.Sprintf("%T", eventLoop),
		Log:      logging.FromWriter(eventLoop.out),
		Reader:   eventLoop.reader,
		Handlers: map[string]kafkaconsumer.Handler{events.SecondaryDbLessonProcessedEventName: eventLoop.handle},
	}
	return consumer.Run(ctx)
}

// handle imports the scores of the date range of the event, then sends SecondaryDbScoreProcessedEvent.
// A value that does not decode is a permanent error; an error of the import or of the send is transient:
// the consumer imports the event again, as a restart did before.
func (eventLoop EventLoop) handle(m kafka.Message) error {
	var event events.SecondaryDbLessonProcessedEvent

	if err := kafkaconsumer.DecodeJSON(m, &event); err != nil {
		return err
	}
	fmt.Fprintf(
		eventLoop.out, "Receive %s %s - %s\n", string(m.Key),
		event.PreviousSecondaryDatabaseDatetime.Format(dateFormat),
		event.CurrentSecondaryDatabaseDatetime.Format(dateFormat),
	)

	err := eventLoop.importer.execute(
		event.PreviousSecondaryDatabaseDatetime, event.CurrentSecondaryDatabaseDatetime,
		event.Year,
	)

	// Loki takes the level from the text: only a failed import may say "error".
	errText := ""
	if err != nil {
		errText = fmt.Sprintf(", error: %v", err)
	}
	fmt.Fprintf(
		eventLoop.out, "Finish processing %s %s - %s%s \n", string(m.Key),
		event.PreviousSecondaryDatabaseDatetime.Format(dateFormat),
		event.CurrentSecondaryDatabaseDatetime.Format(dateFormat),
		errText,
	)

	if err == nil {
		err = eventLoop.metaEventbus.sendSecondaryDbScoreProcessedEvent(event)
	}
	// Loki takes the level from the text: the line of a failure, which the consumer logs, is not this one.
	if err == nil {
		fmt.Fprintf(eventLoop.out, "Message %s processed \n", string(m.Key))
	}
	return err
}
