package main

import (
	"context"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"io"
)

type EventFetcherInterface interface {
	Fetch(context context.Context) interface{}
}

type eventFetcher struct {
	out         io.Writer
	client      SqsApiClientInterface
	sqsQueueUrl *string
	deleter     EventDeleterInterface
	countCache  *countCache
}

func (fetcher eventFetcher) Fetch(context context.Context) (event interface{}) {
	gMInput := &sqs.ReceiveMessageInput{
		QueueUrl:            fetcher.sqsQueueUrl,
		MaxNumberOfMessages: 1,
		WaitTimeSeconds:     20,
	}
	var err error
	var msgResult *sqs.ReceiveMessageOutput
	var sqsMessage *types.Message
	var message *dekanatevents.Message
	var eventReceiveCount uint8

	for context.Err() == nil {
		msgResult, err = fetcher.client.ReceiveMessage(context, gMInput)
		if err != nil && context.Err() == nil {
			fmt.Fprintf(fetcher.out, "Failed to get message: %v \n", err)
			break
		}

		if msgResult == nil || len(msgResult.Messages) == 0 {
			continue
		}

		sqsMessage = &msgResult.Messages[0]

		message, err = dekanatevents.CreateMessage(sqsMessage.Body, sqsMessage.ReceiptHandle)
		isJson := err == nil
		if isJson {
			event, err = message.ToEvent()
		}

		if err == nil && event != nil {
			eventReceiveCount = fetcher.countCache.Get(sqsMessage.MessageId)
			fetcher.countCache.Set(sqsMessage.MessageId, eventReceiveCount+1)
			if eventReceiveCount == 0 {
				trackEventMetrics(event)
			}

			return event
		}

		// Not the message itself: it holds the teacher's session id, IP address and form.
		// Its shape, the names of the fields without their values, tells which form it was.
		shape := ""
		if isJson {
			shape = "; form shape: " + formShape(message)
		}
		fmt.Fprintf(
			fetcher.out, "Failed to decode Event message %s (%d bytes): %v%s \n",
			deref(sqsMessage.MessageId), len(deref(sqsMessage.Body)), err, shape,
		)
		fetcher.deleter.Delete(message.ReceiptHandle)
	}

	return nil
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
