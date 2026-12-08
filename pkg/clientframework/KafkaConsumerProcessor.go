package clientframework

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/segmentio/kafka-go"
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
	defer wg.Done()

	expectedMessageKey := processor.handler.GetExpectedMessageKey()

	if processor.commitThreshold == 0 {
		processor.commitThreshold = defaultCommitThreshold
	}

	if expectedMessageKey == "" || processor.handler.GetExpectedEventType() == nil || processor.disabled {
		return
	}

	_, _ = fmt.Fprintf(processor.out, "Started consuming %T \n", processor.handler)

	consumer := kafkaconsumer.Consumer{
		Name:         fmt.Sprintf("%T", processor.handler),
		Out:          processor.out,
		Reader:       processor.reader,
		Handlers:     map[string]kafkaconsumer.Handler{expectedMessageKey: processor.handle},
		BeforeCommit: processor.handler.Commit,
		CommitEvery:  processor.commitThreshold,
	}
	_ = consumer.Run(ctx)

	_, _ = fmt.Fprintf(processor.out, "ScoreChangedEventHandler done \n")
}

func (processor *KafkaConsumerProcessor) handle(message kafka.Message) error {
	event := processor.handler.GetExpectedEventType()
	err := json.Unmarshal(message.Value, &event)
	if err == nil {
		err = processor.handler.Handle(event)
	}
	return err
}

func (processor *KafkaConsumerProcessor) Disable() {
	processor.disabled = true
}
