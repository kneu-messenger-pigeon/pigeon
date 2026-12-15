package disciplines

import (
	"context"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"io"
	"time"
)

type EventLoop struct {
	out      io.Writer
	reader   events.ReaderInterface
	importer ImporterInterface
}

func (eventLoop EventLoop) execute(ctx context.Context) error {
	consumer := kafkaconsumer.Consumer{
		Name:   fmt.Sprintf("%T", eventLoop),
		Log:    logging.FromWriter(eventLoop.out),
		Reader: eventLoop.reader,
		Handlers: map[string]kafkaconsumer.Handler{
			events.SecondaryDbLoadedEventName: eventLoop.handle,
			events.CurrentYearEventName:       eventLoop.handle,
		},
	}
	return consumer.Run(ctx)
}

// handle imports the disciplines of the date range of the event. A value that does not decode is a permanent
// error; an error of the import is transient: the consumer imports the event again.
func (eventLoop EventLoop) handle(m kafka.Message) error {
	startDatetime, endDatetime, year, err := eventLoop.getDatetimeRangeFromEvent(m)
	if err != nil {
		return err
	}
	if startDatetime.IsZero() {
		fmt.Fprintf(eventLoop.out, "Zero start time, skip event %s\n", m.Key)
		return nil
	}
	return eventLoop.importer.execute(startDatetime, endDatetime, year)
}

// getDatetimeRangeFromEvent returns the date range and the year to import for a CurrentYearEvent or,
// for any other message, a SecondaryDbLoadedEvent.
func (eventLoop EventLoop) getDatetimeRangeFromEvent(m kafka.Message) (time.Time, time.Time, int, error) {
	if events.GetEventName(m.Key) == events.CurrentYearEventName {
		event := events.CurrentYearEvent{}
		if err := kafkaconsumer.DecodeJSON(m, &event); err != nil {
			return time.Time{}, time.Time{}, 0, err
		}

		fmt.Fprintf(
			eventLoop.out, "message at topic/partition/offset %v/%v/%v: %s = %v \n",
			m.Topic, m.Partition, m.Offset, string(m.Key), event,
		)
		now := time.Now()
		return time.Date(event.Year-2, 8, 1, 0, 0, 0, 0, time.Local),
			time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location()),
			event.Year, nil
	}

	event := events.SecondaryDbLoadedEvent{}
	if err := kafkaconsumer.DecodeJSON(m, &event); err != nil {
		return time.Time{}, time.Time{}, 0, err
	}

	fmt.Fprintf(eventLoop.out, "Received Event %T \n", event)
	return event.PreviousSecondaryDatabaseDatetime, event.CurrentSecondaryDatabaseDatetime, event.Year, nil
}
