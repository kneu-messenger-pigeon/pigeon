package clientframework

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/segmentio/kafka-go"
)

type KafkaConsumerProcessor struct {
	// log is the logger of the consumer: its start and its stop (INFO), and the records of kafkaconsumer
	log             *slog.Logger
	reader          events.ReaderInterface
	handler         EventHandlerInterface
	commitThreshold int
	disabled        bool
}

const defaultCommitThreshold = 1000

func (processor *KafkaConsumerProcessor) Execute(ctx context.Context, wg *sync.WaitGroup) {
	defer wg.Done()

	expectedMessageKey := processor.handler.GetExpectedMessageKey()

	if processor.commitThreshold == 0 {
		processor.commitThreshold = defaultCommitThreshold
	}

	if expectedMessageKey == "" || processor.handler.GetExpectedEventType() == nil || processor.disabled {
		return
	}

	name := fmt.Sprintf("%T", processor.handler)
	processor.log.Info("consumer started", "consumer", name)

	consumer := kafkaconsumer.Consumer{
		Name:         name,
		Log:          processor.log,
		Reader:       processor.reader,
		Handlers:     map[string]kafkaconsumer.Handler{expectedMessageKey: processor.handle},
		BeforeCommit: processor.handler.Commit,
		CommitEvery:  processor.commitThreshold,
	}
	_ = consumer.Run(ctx)

	processor.log.Info("consumer stopped", "consumer", name)
}

// handle decodes the message and hands it to the handler. A value that does not decode is a permanent error;
// an error of the handler is transient, unless the handler marks it with kafkaconsumer.Permanent.
func (processor *KafkaConsumerProcessor) handle(message kafka.Message) error {
	event := processor.handler.GetExpectedEventType()
	err := kafkaconsumer.DecodeJSON(message, event)
	if err == nil {
		err = processor.handler.Handle(event)
	}
	return err
}

// Close closes the reader of the processor. Close it once Execute has returned: Execute commits the handled
// messages when ctx is done, which it cannot do with a closed reader.
func (processor *KafkaConsumerProcessor) Close() error {
	return processor.reader.Close()
}

func (processor *KafkaConsumerProcessor) Disable() {
	processor.disabled = true
}
