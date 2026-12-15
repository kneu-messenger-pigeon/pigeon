package disciplines

import (
	"context"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/segmentio/kafka-go"
	"log/slog"
	"time"
)

type EventLoop struct {
	log      *slog.Logger
	reader   events.ReaderInterface
	importer ImporterInterface
}

func (eventLoop EventLoop) execute(ctx context.Context) error {
	handle := func(m kafka.Message) error {
		return eventLoop.handle(ctx, m)
	}
	consumer := kafkaconsumer.Consumer{
		Name:   fmt.Sprintf("%T", eventLoop),
		Log:    eventLoop.log,
		Reader: eventLoop.reader,
		Handlers: map[string]kafkaconsumer.Handler{
			events.SecondaryDbLoadedEventName: handle,
			events.CurrentYearEventName:       handle,
		},
	}
	return consumer.Run(ctx)
}

// handle imports the disciplines of the date range of the event. A value that does not decode is a permanent
// error; an error of the import is transient: the consumer imports the event again. The end of ctx stops the import,
// which then returns ctx.Err(): the consumer leaves the event uncommitted, to import again after the restart.
func (eventLoop EventLoop) handle(ctx context.Context, m kafka.Message) error {
	startDatetime, endDatetime, year, err := eventLoop.getDatetimeRangeFromEvent(m)
	if err != nil {
		return err
	}
	if startDatetime.IsZero() {
		eventLoop.log.Info("event without a start time skipped", "event", events.GetEventName(m.Key), "year", year)
		return nil
	}
	eventLoop.log.Info("event received", "event", events.GetEventName(m.Key), "from", startDatetime, "to", endDatetime, "year", year)
	return eventLoop.importer.execute(ctx, startDatetime, endDatetime, year)
}

// getDatetimeRangeFromEvent returns the date range and the year to import for a CurrentYearEvent or,
// for any other message, a SecondaryDbLoadedEvent.
func (eventLoop EventLoop) getDatetimeRangeFromEvent(m kafka.Message) (time.Time, time.Time, int, error) {
	if events.GetEventName(m.Key) == events.CurrentYearEventName {
		event := events.CurrentYearEvent{}
		if err := kafkaconsumer.DecodeJSON(m, &event); err != nil {
			return time.Time{}, time.Time{}, 0, err
		}

		now := time.Now()
		return time.Date(event.Year-2, 8, 1, 0, 0, 0, 0, time.Local),
			time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location()),
			event.Year, nil
	}

	event := events.SecondaryDbLoadedEvent{}
	if err := kafkaconsumer.DecodeJSON(m, &event); err != nil {
		return time.Time{}, time.Time{}, 0, err
	}

	return event.PreviousSecondaryDatabaseDatetime, event.CurrentSecondaryDatabaseDatetime, event.Year, nil
}
