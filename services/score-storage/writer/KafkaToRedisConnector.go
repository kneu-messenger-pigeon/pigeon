package writer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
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

func (connector *KafkaToRedisConnector) execute(ctx context.Context, wg *sync.WaitGroup) {
	var err error
	var message kafka.Message
	var messagesToCommit []kafka.Message
	var fetchContext = ctx
	var fetchContextCancel = func() {}

	connector.writer.setRedis(connector.redis)
	expectedMessageKey := connector.writer.getExpectedMessageKey()

	if expectedMessageKey == "" || connector.writer.getExpectedEventType() == nil {
		wg.Done()
		return
	}

	fmt.Fprintf(connector.out, "%T connector started \n", connector.writer)

	for ctx.Err() == nil {
		message, err = connector.reader.FetchMessage(fetchContext)
		if err == nil && events.GetEventName(message.Key) == expectedMessageKey {
			event := connector.writer.getExpectedEventType()
			err = json.Unmarshal(message.Value, &event)
			if err == nil {
				err = connector.writer.write(event)
			}
		}
		if err == nil {
			if len(messagesToCommit) == 0 {
				fetchContext, fetchContextCancel = context.WithTimeout(ctx, time.Second*60)
			}

			messagesToCommit = append(messagesToCommit, message)
		}

		if len(messagesToCommit) != 0 && (len(messagesToCommit) >= 5000 || fetchContext.Err() != nil) {
			// revert context with time to usual
			fetchContextCancel()
			fetchContext = ctx
			err = connector.reader.CommitMessages(context.Background(), messagesToCommit...)
			// Loki takes the level from the text: a success line must not say "err", a failure is logged below.
			if err == nil {
				fmt.Fprintf(connector.out, "%T Commit %d messages \n", connector.writer, len(messagesToCommit))
				messagesToCommit = []kafka.Message{}
			} else {
				err = fmt.Errorf("commit %d messages: %w", len(messagesToCommit), err)
			}
		}

		if err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintf(connector.out, "%T error: %v \n", connector.writer, err)
		}
	}
	fetchContextCancel()

	wg.Done()
}
