package disciplines

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"io"
	"time"
)

type EventLoop struct {
	out      io.Writer
	reader   events.ReaderInterface
	importer ImporterInterface
}

func (eventLoop EventLoop) execute(ctx context.Context) (err error) {
	for {
		var m kafka.Message
		m, err = eventLoop.reader.FetchMessage(ctx)
		if err != nil {
			return
		}

		startDatetime, endDatetime, year := eventLoop.getDatetimeRangeFromEvent(m)
		if startDatetime.IsZero() {
			fmt.Fprintf(eventLoop.out, "Zero start time, skip event %s\n", m.Key)
		} else {
			err = eventLoop.importer.execute(startDatetime, endDatetime, year)
			if err != nil {
				return err
			}
		}

		err = eventLoop.reader.CommitMessages(context.Background(), m)
		if err != nil {
			return
		}
	}
}

func (eventLoop EventLoop) getDatetimeRangeFromEvent(m kafka.Message) (time.Time, time.Time, int) {
	var err error
	switch events.GetEventName(m.Key) {
	case events.SecondaryDbLoadedEventName:
		event := events.SecondaryDbLoadedEvent{}
		err = json.Unmarshal(m.Value, &event)

		if err != nil {
			fmt.Fprintf(eventLoop.out, "Received Event %T, error: %v \n", event, err)
			break
		}

		fmt.Fprintf(eventLoop.out, "Received Event %T \n", event)
		return event.PreviousSecondaryDatabaseDatetime, event.CurrentSecondaryDatabaseDatetime, event.Year

	case events.CurrentYearEventName:
		event := events.CurrentYearEvent{}
		err = json.Unmarshal(m.Value, &event)

		if err != nil {
			fmt.Fprintf(
				eventLoop.out, "message at topic/partition/offset %v/%v/%v: %s, error: %v \n",
				m.Topic, m.Partition, m.Offset, string(m.Key), err,
			)
			break
		}

		fmt.Fprintf(
			eventLoop.out, "message at topic/partition/offset %v/%v/%v: %s = %v \n",
			m.Topic, m.Partition, m.Offset, string(m.Key), event,
		)
		now := time.Now()
		return time.Date(event.Year-2, 8, 1, 0, 0, 0, 0, time.Local),
			time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location()),
			event.Year
	}

	return time.Time{}, time.Time{}, 0
}
