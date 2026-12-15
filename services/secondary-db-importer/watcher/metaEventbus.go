package watcher

import (
	"context"
	"encoding/json"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"log/slog"
	"time"
)

type MetaEventbusInterface interface {
	sendSecondaryDbLoadedEvent(currentDatabaseStateDatetime time.Time, previousDatabaseStateDatetime time.Time, year int) error
	sendCurrentYearEvent(year int) error
}

type MetaEventbus struct {
	writer events.WriterInterface
	log    *slog.Logger
}

func (metaEventbus MetaEventbus) writeMessage(eventName string, event interface{}) error {
	payload, _ := json.Marshal(event)
	return metaEventbus.writer.WriteMessages(context.Background(),
		kafka.Message{
			Key:   []byte(eventName),
			Value: payload,
		},
	)
}

func (metaEventbus MetaEventbus) sendSecondaryDbLoadedEvent(currentDatabaseStateDatetime time.Time, previousDatabaseStateDatetime time.Time, year int) error {
	if previousDatabaseStateDatetime.IsZero() {
		previousDatabaseStateDatetime = time.Date(
			year, 8, 1,
			0, 0, 0, 0, currentDatabaseStateDatetime.Location(),
		)
	}

	err := metaEventbus.writeMessage(events.SecondaryDbLoadedEventName, events.SecondaryDbLoadedEvent{
		CurrentSecondaryDatabaseDatetime:  currentDatabaseStateDatetime,
		PreviousSecondaryDatabaseDatetime: previousDatabaseStateDatetime,
		Year:                              year,
	})
	if err == nil {
		metaEventbus.log.Info(
			"event sent", "event", events.SecondaryDbLoadedEventName,
			"from", previousDatabaseStateDatetime, "to", currentDatabaseStateDatetime, "year", year,
		)
	}
	return err
}

func (metaEventbus MetaEventbus) sendCurrentYearEvent(year int) error {
	err := metaEventbus.writeMessage(events.CurrentYearEventName, events.CurrentYearEvent{
		Year: year,
	})
	if err == nil {
		metaEventbus.log.Info("event sent", "event", events.CurrentYearEventName, "year", year)
	}
	return err
}
