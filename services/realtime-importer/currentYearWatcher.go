package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/filestorage"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"io"
	"time"
)

const YearStorageLength = 2

type CurrentYearGetterInterface interface {
	GetYear() int
}

type CurrentYearWatcherInterface interface {
	CurrentYearGetterInterface
	Execute(context.Context)
}

type CurrentYearWatcher struct {
	out     io.Writer
	storage filestorage.Interface
	reader  events.ReaderInterface
	year    uint16
}

func (watcher *CurrentYearWatcher) Execute(ctx context.Context) {
	yearBytes, _ := watcher.storage.Get()
	if yearBytes != nil && len(yearBytes) == YearStorageLength {
		watcher.year = binary.LittleEndian.Uint16(yearBytes)
	}
	if watcher.year < 2022 {
		watcher.year = uint16((time.Now().Year()*12 + int(time.Now().Month()) - 8) / 12)
	}

	consumer := kafkaconsumer.Consumer{
		Name:        "Year watcher",
		Log:         logging.FromWriter(watcher.out),
		Reader:      watcher.reader,
		Handlers:    map[string]kafkaconsumer.Handler{events.SecondaryDbLoadedEventName: watcher.handle},
		CommitEvery: 1,
	}
	_ = consumer.Run(ctx)
}

// handle keeps the year of the event. A value that does not decode is a permanent error; an error of the
// storage is transient: the consumer handles the event again.
func (watcher *CurrentYearWatcher) handle(m kafka.Message) error {
	var event events.SecondaryDbLoadedEvent
	err := kafkaconsumer.DecodeJSON(m, &event)
	if err == nil {
		watcher.year = uint16(event.Year)

		yearBytes := make([]byte, YearStorageLength)
		binary.LittleEndian.PutUint16(yearBytes, watcher.year)
		err = watcher.storage.Set(yearBytes)
	}
	if err == nil {
		fmt.Fprintf(watcher.out, "[%s] New year received: %d\n", t(), event.Year)
	}
	return err
}

func (watcher *CurrentYearWatcher) GetYear() int {
	return int(watcher.year)
}
