package main

import (
	"context"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"io"
	"sync"
)

type EventDeleterInterface interface {
	Execute(ctx context.Context)
	Delete(event any)
}

type EventDeleter struct {
	out         io.Writer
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
			fmt.Fprintf(deleter.out, "[%s] Deleting message with receipt: %s... \n", t(), (*receiptHandle)[0:10])
			dMInput := &sqs.DeleteMessageInput{
				QueueUrl:      deleter.sqsQueueUrl,
				ReceiptHandle: receiptHandle,
			}

			_, err := deleter.client.DeleteMessage(context.Background(), dMInput)
			if err != nil {
				fmt.Fprintf(deleter.out, "[%s] Failed to remove message %s: %v \n", t(), *receiptHandle, err)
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
		fmt.Fprintf(deleter.out, "Wrong input event type: %T \n", event)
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
