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

		if err == nil && string(m.Key) == events.SecondaryDbLessonProcessedEventName {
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

			fmt.Fprintf(
				eventLoop.out, "Finish processing %s %s - %s. Error: %v \n", string(m.Key),
				event.PreviousSecondaryDatabaseDatetime.Format(dateFormat),
				event.CurrentSecondaryDatabaseDatetime.Format(dateFormat),
				err,
			)

			if err == nil {
				err = eventLoop.metaEventbus.sendSecondaryDbScoreProcessedEvent(event)
			}
		}

		fmt.Fprintf(eventLoop.out, "Message %s processed - error: %v \n", string(m.Key), err)
		if err == nil {
			err = eventLoop.reader.CommitMessages(context.Background(), m)
		}
	}

	return
}
