package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/services/realtime-importer/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"strings"
	"testing"
)

var sqsQueueUrl = "test-sqs-url"

func TestEventFetcher_Fetch(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		incomingLessonCreateTotal.Set(0)

		expectedEvent := dekanatevents.LessonCreateEvent{
			CommonEventData: dekanatevents.CommonEventData{
				Timestamp:    1673000000,
				SessionId:    "00AB0000-0000-0000-0000-000CD0000AA0",
				LessonId:     "0",
				DisciplineId: "193000",
				Semester:     "0",
			},
			TypeId:    "1",
			Date:      "23.12.2022",
			TeacherId: "9999",
		}

		actualEvent, _ := fetchMessage(t, expectedEvent.ToMessage().ToJson(), false)

		assert.IsType(t, dekanatevents.LessonCreateEvent{}, actualEvent)
		event := actualEvent.(dekanatevents.LessonCreateEvent)

		assert.Equal(t, uint(0), event.GetLessonId())
		assert.Equal(t, uint(193000), event.GetDisciplineId())
		assert.Equal(t, "0", event.Semester)

		assert.Equal(t, uint64(1), incomingLessonCreateTotal.Get())

	})

	t.Run("Wrong form", func(t *testing.T) {
		testEvent := dekanatevents.ScoreEditEvent{
			CommonEventData: dekanatevents.CommonEventData{
				Timestamp:    1673000000,
				SessionId:    "99FED80A-2E33-40CB-9CEF-01E25B5AA66B",
				LessonId:     "999999",
				DisciplineId: "188619",
				Semester:     "0",
			},
			Date: "18.12.2022",
			Scores: map[int]map[uint8]string{
				110030: {
					1: "",
				},
				110054: {
					1: "нб/нп",
					2: "",
				},
				110055: {
					1: "",
					2: "",
				},
			},
		}

		testEventJson := testEvent.ToMessage().ToJson()
		*testEventJson = strings.Replace(*testEventJson, `"st`, `"__`, -1)
		actualEvent, out := fetchMessage(t, testEventJson, true)

		assert.Nil(t, actualEvent)
		assert.Equal(
			t,
			fmt.Sprintf(
				`{"level":"WARN","msg":"message not decoded, deleted","message_id":"MessageId","bytes":%d,`+
					`"error":"Unknown form: n=4, action=","form_shape":`+
					`"n=4, action=-, referer=-, hasChanges=false, changed=unknown, fields(11)=__#_#-#×5 d# hlf n prt prti sesID"}`+"\n",
				len(*testEventJson),
			),
			out,
		)
		assert.NotContains(t, out, testEvent.SessionId)
	})

	t.Run("Invalid form", func(t *testing.T) {
		messageJson := `{
			"timestamp": 1673000000,
			"ip": "192.0.2.10",
			"referer": "https://dekanat.example.com/cgi-bin/teachers.cgi?sesID=99FED80A-2E33-40CB-9CEF-01E25B5AA66B&n=7",
			"formHasChanges": true,
			"form": {
				"n": "7",
				"sesID": "99FED80A-2E33-40CB-9CEF-01E25B5AA66B",
				"st110054_1": "нб/нп",
				"st110055_1": "88"
			},
			"formPreviousValues": {"st110055_1": "75"}
		}`
		actualEvent, out := fetchMessage(t, &messageJson, true)

		assert.Nil(t, actualEvent)
		assert.Equal(
			t,
			fmt.Sprintf(
				`{"level":"WARN","msg":"message not decoded, deleted","message_id":"MessageId","bytes":%d,"error":"invalid form",`+
					`"form_shape":"n=7, action=-, referer=dekanat.example.com/cgi-bin/teachers.cgi, hasChanges=true, changed=st#_#, `+
					`fields(4)=n sesID st#_#×2"}`+"\n",
				len(messageJson),
			),
			out,
		)
		for _, secret := range []string{"99FED80A", "192.0.2.10", "110054", "нб/нп", "88", "75"} {
			assert.NotContains(t, out, secret)
		}
	})

	t.Run("Fetch wrong message", func(t *testing.T) {
		wrongJson := `test`
		actualEvent, out := fetchMessage(t, &wrongJson, true)

		assert.Nil(t, actualEvent)
		assert.Contains(t, out, `{"level":"WARN","msg":"message not decoded, deleted","message_id":"MessageId","bytes":4,"error":"invalid character`)
	})

	t.Run("failed to fetch message from SQS", func(t *testing.T) {
		out := &bytes.Buffer{}
		expectedError := errors.New("expected error")

		sqsClientMock := mocks.NewSqsApiClientInterface(t)

		sqsClientMock.On(
			"ReceiveMessage",
			mock.MatchedBy(func(ctx context.Context) bool { return true }),
			mock.IsType(&sqs.ReceiveMessageInput{}),
		).Return(nil, expectedError).Once()

		fetcher := eventFetcher{
			log:         logging.NewWithoutTime(out),
			sqsQueueUrl: &sqsQueueUrl,
			client:      sqsClientMock,
			countCache:  NewCountCache(1),
		}

		// Fetch returns on the error, the context is not needed to stop it
		ctx, cancel := context.WithCancel(context.Background())
		actualEvent := fetcher.Fetch(ctx)
		cancel()

		sqsClientMock.AssertExpectations(t)
		assert.Nil(t, actualEvent)
		assert.Contains(t, out.String(), expectedError.Error())
	})
}

func fetchMessage(t *testing.T, messageJSON *string, expectDelete bool) (interface{}, string) {
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sqsClientMock := mocks.NewSqsApiClientInterface(t)
	deleterMock := mocks.NewEventDeleterInterface(t)

	receiptHandle := "ReceiptHandle"
	messageId := "MessageId"
	sqsMessageOutput := &sqs.ReceiveMessageOutput{
		Messages: []sqstypes.Message{
			{
				ReceiptHandle: &receiptHandle,
				Body:          aws.String(*messageJSON),
				MessageId:     &messageId,
			},
		},
	}

	sqsClientMock.On(
		"ReceiveMessage",
		mock.MatchedBy(func(ctx context.Context) bool { return true }),
		mock.IsType(&sqs.ReceiveMessageInput{}),
	).Return(sqsMessageOutput, nil).Once()

	// Fetch returns the first valid event, otherwise it keeps receiving until the context is cancelled
	sqsClientMock.On(
		"ReceiveMessage",
		mock.MatchedBy(func(ctx context.Context) bool { return true }),
		mock.IsType(&sqs.ReceiveMessageInput{}),
	).Return(&sqs.ReceiveMessageOutput{}, nil).Run(func(mock.Arguments) { cancel() })

	if expectDelete {
		deleterMock.On("Delete", sqsMessageOutput.Messages[0].ReceiptHandle).Once().Return(nil)
	}

	fetcher := eventFetcher{
		log:         logging.NewWithoutTime(&out),
		sqsQueueUrl: &sqsQueueUrl,
		client:      sqsClientMock,
		deleter:     deleterMock,
		countCache:  NewCountCache(1),
	}

	actualEvent := fetcher.Fetch(ctx)

	sqsClientMock.AssertExpectations(t)
	deleterMock.AssertExpectations(t)

	return actualEvent, out.String()
}

func TestDeref(t *testing.T) {
	value := "value"
	assert.Equal(t, "value", deref(&value))
	assert.Equal(t, "", deref(nil))
}
