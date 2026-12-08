package clientframework

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"io"
	"sync"
	"time"
)

type KafkaConsumerProcessor struct {
	out             io.Writer
	reader          events.ReaderInterface
	handler         EventHandlerInterface
	commitThreshold int
	disabled        bool
}

const defaultCommitThreshold = 1000

func (processor *KafkaConsumerProcessor) Execute(ctx context.Context, wg *sync.WaitGroup) {
	var err error
	var message kafka.Message
	var messagesToCommit []kafka.Message
	var fetchContext = ctx
	var fetchContextCancel func()

	expectedMessageKey := processor.handler.GetExpectedMessageKey()

	if processor.commitThreshold == 0 {
		processor.commitThreshold = defaultCommitThreshold
	}

	if expectedMessageKey == "" || processor.handler.GetExpectedEventType() == nil || processor.disabled {
		wg.Done()
		return
	}

	_, _ = fmt.Fprintf(processor.out, "Started consuming %T \n", processor.handler)

	for ctx.Err() == nil {
		message, err = processor.reader.FetchMessage(fetchContext)
		if err == nil && events.GetEventName(message.Key) == expectedMessageKey {
			event := processor.handler.GetExpectedEventType()
			err = json.Unmarshal(message.Value, &event)
			if err == nil {
				err = processor.handler.Handle(event)
			}
		}
		if err == nil {
			if len(messagesToCommit) == 0 {
				// set context with timeout to make sure that every 60 seconds we Execute Commit
				fetchContext, fetchContextCancel = context.WithTimeout(ctx, time.Second*60)
			}
			messagesToCommit = append(messagesToCommit, message)
		}

		if len(messagesToCommit) != 0 && (len(messagesToCommit) >= processor.commitThreshold || fetchContext.Err() != nil) {
			// revert context with time to usual
			fetchContext = ctx
			err = processor.handler.Commit()
			if err == nil {
				err = processor.reader.CommitMessages(context.Background(), messagesToCommit...)
			}
			// Loki takes the level from the text: a success line must not say "err", a failure is logged below.
			if err == nil {
				_, _ = fmt.Fprintf(processor.out, "%T Commit %d messages \n", processor.handler, len(messagesToCommit))
				messagesToCommit = []kafka.Message{}
			} else {
				err = fmt.Errorf("commit %d messages: %w", len(messagesToCommit), err)
			}
		}

		if err != nil && !errors.Is(err, context.Canceled) {
			_, _ = fmt.Fprintf(processor.out, "%T error: %v \n", processor.handler, err)
		}
	}
	if fetchContextCancel != nil {
		fetchContextCancel()
	}

	_, _ = fmt.Fprintf(processor.out, "ScoreChangedEventHandler done \n")

	wg.Done()
}

func (processor *KafkaConsumerProcessor) Disable() {
	processor.disabled = true
}
