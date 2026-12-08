package writer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
)

type KafkaToRedisMetaEventsConnector struct {
	out                   io.Writer
	reader                events.ReaderInterface
	redis                 redis.UniversalClient
	currentYearWriter     WriterInterface
	lessonTypesListWriter WriterInterface
}

func (connector *KafkaToRedisMetaEventsConnector) execute(ctx context.Context, wg *sync.WaitGroup) {
	defer wg.Done()

	if connector.currentYearWriter == nil || connector.lessonTypesListWriter == nil {
		return
	}

	connector.currentYearWriter.setRedis(connector.redis)
	connector.lessonTypesListWriter.setRedis(connector.redis)

	fmt.Fprintf(connector.out, "%T connector started \n", connector)

	consumer := kafkaconsumer.Consumer{
		Name:   fmt.Sprintf("%T", connector),
		Out:    connector.out,
		Reader: connector.reader,
		Handlers: map[string]kafkaconsumer.Handler{
			events.CurrentYearEventName: func(message kafka.Message) error {
				return writeEvent(message, &events.CurrentYearEvent{}, connector.currentYearWriter)
			},
			events.LessonTypesListName: func(message kafka.Message) error {
				return writeEvent(message, &events.LessonTypesList{}, connector.lessonTypesListWriter)
			},
		},
		// each message is committed once written: they are few
		CommitEvery: 1,
	}
	_ = consumer.Run(ctx)
}

// writeEvent decodes the message into event and writes it with writer.
func writeEvent(message kafka.Message, event any, writer WriterInterface) error {
	err := json.Unmarshal(message.Value, event)
	if err == nil {
		err = writer.write(event)
	}
	return err
}
