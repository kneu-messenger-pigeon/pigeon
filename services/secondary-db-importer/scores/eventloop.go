package scores

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"io"
)

type EventLoop struct {
	out          io.Writer
	metaEventbus MetaEventbusInterface
	reader       events.ReaderInterface
	importer     ImporterInterface
}

func (eventLoop EventLoop) execute(ctx context.Context) (err error) {
	var event events.SecondaryDbLessonProcessedEvent
	var m kafka.Message
	for err == nil {
		m, err = eventLoop.reader.FetchMessage(ctx)

		if err == nil && events.GetEventName(m.Key) == events.SecondaryDbLessonProcessedEventName {
			_ = json.Unmarshal(m.Value, &event)
			fmt.Fprintf(
				eventLoop.out, "Receive %s %s - %s\n", string(m.Key),
				event.PreviousSecondaryDatabaseDatetime.Format(dateFormat),
				event.CurrentSecondaryDatabaseDatetime.Format(dateFormat),
			)

			err = eventLoop.importer.execute(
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
		}

		// An error ends the loop: the supervisor logs it, unless it is the cancel of a shutdown.
		if err == nil {
			fmt.Fprintf(eventLoop.out, "Message %s processed \n", string(m.Key))
			err = eventLoop.reader.CommitMessages(context.Background(), m)
		}
	}

	return
}
