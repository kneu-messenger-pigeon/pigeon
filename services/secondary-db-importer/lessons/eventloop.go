package lessons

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
	fmt.Fprintf(
		eventLoop.out, "Receive %s %s - %s\n", string(m.Key),
		event.PreviousSecondaryDatabaseDatetime.Format(dateFormat),
		event.CurrentSecondaryDatabaseDatetime.Format(dateFormat),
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
		err = eventLoop.metaEventbus.sendSecondaryDbLessonProcessedEventName(event)
	}
	return err
}
