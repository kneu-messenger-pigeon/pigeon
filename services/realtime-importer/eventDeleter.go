package main

import (
	"context"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"log/slog"
	"sync"
)

type EventDeleterInterface interface {
	Execute(ctx context.Context)
	Delete(event any)
}

type EventDeleter struct {
	log         *slog.Logger
	client      SqsApiClientInterface
	sqsQueueUrl *string
	queue       chan *string
	queueOnce   sync.Once
}

func (deleter *EventDeleter) Execute(ctx context.Context) {
	queue := deleter.getQueue()
	var receiptHandle *string

	for {
		select {
		case <-ctx.Done():
			close(queue)
			return

		case receiptHandle = <-queue:
			deleter.log.Debug("deleting message", "receipt", (*receiptHandle)[0:10])
			dMInput := &sqs.DeleteMessageInput{
				QueueUrl:      deleter.sqsQueueUrl,
				ReceiptHandle: receiptHandle,
			}

			_, err := deleter.client.DeleteMessage(context.Background(), dMInput)
			if err != nil {
				deleter.log.Error("delete failed", "receipt", (*receiptHandle)[0:10], "error", err)
			}
		}
	}
}

func (deleter *EventDeleter) Delete(event any) {
	var receiptHandle *string
	switch event.(type) {
	case *string:
		receiptHandle = event.(*string)

	case dekanatevents.ScoreEditEvent:
		receiptHandle = event.(dekanatevents.ScoreEditEvent).ReceiptHandle

	case dekanatevents.LessonCreateEvent:
		receiptHandle = event.(dekanatevents.LessonCreateEvent).ReceiptHandle

	case dekanatevents.LessonEditEvent:
		receiptHandle = event.(dekanatevents.LessonEditEvent).ReceiptHandle
	case dekanatevents.LessonDeletedEvent:
		receiptHandle = event.(dekanatevents.LessonDeletedEvent).ReceiptHandle

	default:
		deleter.log.Error("unexpected event type", "event", fmt.Sprintf("%T", event))
		return
	}

	if receiptHandle != nil {
		deleter.getQueue() <- receiptHandle
	}
}

// getQueue returns the queue of receipt handles to delete and creates it on first use.
// Execute runs in its own goroutine, while Delete is called from other ones,
// so the queue is created exactly once under sync.Once: every caller gets the same, non-nil channel.
func (deleter *EventDeleter) getQueue() chan *string {
	deleter.queueOnce.Do(func() {
		deleter.queue = make(chan *string)
	})
	return deleter.queue
}
