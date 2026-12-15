package delayeddeleter

import (
	"bytes"
	"context"
	"errors"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redismock/v9"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"google.golang.org/protobuf/proto"
	"sync"
	"testing"
	"time"
)

func TestWelcomeAnonymousMessageDelayedDeleter(t *testing.T) {
	matchTask := func(expectedTask *contracts.DeleteTask, actualTask *contracts.DeleteTask) bool {
		if expectedTask == nil && actualTask == nil {
			return true
		}

		return expectedTask.ScheduledAt == actualTask.ScheduledAt &&
			expectedTask.MessageId == actualTask.MessageId &&
			expectedTask.ChatId == actualTask.ChatId
	}

	// waitHandled waits until HandleDeleteTask has been called n times; the timeout only bounds a failing test.
	waitHandled := func(t *testing.T, handled <-chan struct{}, n int) {
		t.Helper()
		for i := 1; i <= n; i++ {
			select {
			case <-handled:
			case <-time.After(time.Second * 10):
				t.Fatalf("timed out waiting for HandleDeleteTask call %d of %d", i, n)
			}
		}
	}
	signal := func(handled chan<- struct{}) func(mock.Arguments) {
		return func(mock.Arguments) { handled <- struct{}{} }
	}

	t.Run("success", func(t *testing.T) {
		task1 := contracts.DeleteTask{
			ScheduledAt: time.Now().Add(time.Second * 2).Unix(),
			MessageId:   1,
			ChatId:      2,
		}

		task2 := contracts.DeleteTask{
			ScheduledAt: time.Now().Add(time.Second * 4).Unix(),
			MessageId:   10,
			ChatId:      20,
		}

		task1FoundCount := 0
		task2FoundCount := 0
		taskNotFoundCount := 0

		handled := make(chan struct{}, 2)
		handler := mocks.NewDeleteHandlerInterface(t)
		handler.On("HandleDeleteTask", mock.Anything).Times(2).Run(signal(handled)).Return(
			func(task *contracts.DeleteTask) error {
				if matchTask(&task1, task) {
					task1FoundCount++
					return nil
				}

				if matchTask(&task2, task) {
					task2FoundCount++
					return nil
				}

				taskNotFoundCount++
				return errors.New("unexpected task")
			},
		)

		out := &bytes.Buffer{}
		redisClient := redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    miniredis.RunT(t).Addr(),
		})

		delayedDeleter := NewWelcomeAnonymousMessageDelayedDeleter(redisClient, logging.NewWithoutTime(out), "test")
		delayedDeleter.waitingTimeout = time.Second
		delayedDeleter.SetHandler(handler)

		ctx, cancel := context.WithCancel(context.Background())
		wg := &sync.WaitGroup{}
		wg.Add(1)
		go delayedDeleter.Execute(ctx, wg)

		delayedDeleter.AddToQueue(&task1)
		delayedDeleter.AddToQueue(&task2)

		waitHandled(t, handled, 2)
		cancel()
		// Execute returns only after the handler calls and writes to out, so they can be read safely now
		wg.Wait()

		assert.Equal(t, 1, task1FoundCount, "Task 1 should be found once")
		assert.Equal(t, 1, task2FoundCount, "Task 2 should be found once")
		assert.Empty(t, taskNotFoundCount, "No unexpected tasks should be found")
		assert.Empty(t, out.String(), "No error should be printed")
	})

	t.Run("errorUnmarshal", func(t *testing.T) {
		task1 := contracts.DeleteTask{
			ScheduledAt: time.Now().Unix(),
			MessageId:   30,
			ChatId:      40,
		}

		task2 := contracts.DeleteTask{
			ScheduledAt: time.Now().Unix(),
			MessageId:   35,
			ChatId:      45,
		}

		handled := make(chan struct{}, 2)
		handler := mocks.NewDeleteHandlerInterface(t)
		handler.On("HandleDeleteTask", mock.Anything).Times(2).Run(signal(handled)).Return(nil)

		redisClient := redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    miniredis.RunT(t).Addr(),
		})

		out := &bytes.Buffer{}
		delayedDeleter := NewWelcomeAnonymousMessageDelayedDeleter(redisClient, logging.NewWithoutTime(out), "test-errorDequeue")
		delayedDeleter.waitingTimeout = time.Second
		delayedDeleter.SetHandler(handler)

		err := redisClient.LPush(context.Background(), delayedDeleter.queueName, "serializations-errors").Err()
		assert.NoError(t, err)

		delayedDeleter.AddToQueue(&task1)
		delayedDeleter.AddToQueue(&task2)

		ctx, cancel := context.WithCancel(context.Background())
		wg := &sync.WaitGroup{}
		wg.Add(1)
		go delayedDeleter.Execute(ctx, wg)

		waitHandled(t, handled, 2)
		cancel()
		wg.Wait()

		assert.Regexp(t, `^\{"level":"WARN","msg":"delete task not decoded, dropped","error":"[^"]+"\}\n$`, out.String())
	})

	t.Run("errorDequeue", func(t *testing.T) {
		expectedErr := errors.New("dequeue error")
		task1 := contracts.DeleteTask{
			ScheduledAt: time.Now().Unix(),
			MessageId:   50,
			ChatId:      60,
		}
		task1Serialized, _ := proto.Marshal(&task1)

		handled := make(chan struct{}, 1)
		handler := mocks.NewDeleteHandlerInterface(t)
		handler.On("HandleDeleteTask", mock.Anything).Times(1).Run(signal(handled)).Return(nil)

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		out := &bytes.Buffer{}
		delayedDeleter := NewWelcomeAnonymousMessageDelayedDeleter(redisClient, logging.NewWithoutTime(out), "test-errorDequeue")
		delayedDeleter.waitingTimeout = time.Second
		delayedDeleter.SetHandler(handler)

		redisMock.ExpectLRange(delayedDeleter.queueName, -1, -1).SetVal([]string{
			string(task1Serialized),
		})
		redisMock.ExpectRPop(delayedDeleter.queueName).SetErr(expectedErr)

		ctx, cancel := context.WithCancel(context.Background())
		wg := &sync.WaitGroup{}
		wg.Add(1)
		go delayedDeleter.Execute(ctx, wg)

		waitHandled(t, handled, 1)
		// the failed dequeue right after the handler call is logged before Execute checks ctx again
		cancel()
		wg.Wait()

		assert.Equal(t, `{"level":"ERROR","msg":"delete task not dequeued","error":"dequeue error"}`+"\n", out.String())
	})
}
