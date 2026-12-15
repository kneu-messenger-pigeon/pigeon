package writer

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
)

type ConnectorInterface interface {
	execute(ctx context.Context, wg *sync.WaitGroup)
}

type KafkaToRedisConnector struct {
	out    io.Writer
	reader events.ReaderInterface
	redis  redis.UniversalClient
	writer WriterInterface
}

const RedisBackgroundSaveInProgress = "ERR Background save already in progress"

// connectorCommitEvery is the number of written messages that one commit of a connector takes at most.
const connectorCommitEvery = 5000

func (connector *KafkaToRedisConnector) execute(ctx context.Context, wg *sync.WaitGroup) {
	defer wg.Done()

	connector.writer.setRedis(connector.redis)
	expectedMessageKey := connector.writer.getExpectedMessageKey()

	if expectedMessageKey == "" || connector.writer.getExpectedEventType() == nil {
		return
	}

	fmt.Fprintf(connector.out, "%T connector started \n", connector.writer)

	consumer := kafkaconsumer.Consumer{
		Name:   fmt.Sprintf("%T", connector.writer),
		Log:    logging.FromWriter(connector.out),
		Reader: connector.reader,
		Handlers: map[string]kafkaconsumer.Handler{expectedMessageKey: func(message kafka.Message) error {
			return writeEvent(message, connector.writer.getExpectedEventType(), connector.writer)
		}},
		CommitEvery: connectorCommitEvery,
	}
	_ = consumer.Run(ctx)
}
