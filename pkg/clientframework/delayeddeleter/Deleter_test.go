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
	"io"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// failingCommandHook fails the calls of the command name (lowercase, as "evalsha") to Redis while fail returns true,
// and passes the other calls to Redis.
type failingCommandHook struct {
	name string
	fail func() bool
}

func (hook failingCommandHook) DialHook(next redis.DialHook) redis.DialHook {
	return next
}

func (hook failingCommandHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == hook.name && hook.fail() {
			err := errors.New(hook.name + " failed")
			cmd.SetErr(err)
			return err
		}
		return next(ctx, cmd)
	}
}

func (hook failingCommandHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// lineWriter is the io.Writer of the logger for the tests that wait for a record of Execute: the logger writes
// each record in one Write, which the test receives with next.
type lineWriter chan string

func (w lineWriter) Write(p []byte) (int, error) {
	w <- string(p)
	return len(p), nil
}

// next waits for the next record; the timeout only bounds a failing test.
func (w lineWriter) next(t *testing.T) string {
	t.Helper()
	select {
	case line := <-w:
		return line
	case <-time.After(time.Second * 10):
		t.Fatal("timed out waiting for a record")
		return ""
	}
}

// newRoundDeleter makes the deleter of a queue in a new miniredis for a test that calls handleDueTasks itself, with
// handler and its records written to out, and returns the client and the server of that Redis too.
func newRoundDeleter(t *testing.T, handler contracts.DeleteHandlerInterface, out io.Writer) (*Deleter, *redis.Client, *miniredis.Miniredis) {
	t.Helper()
	redisServer := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{
		Network: "tcp",
		Addr:    redisServer.Addr(),
	})
	t.Cleanup(func() { _ = redisClient.Close() })

	deleter := NewWelcomeAnonymousMessageDelayedDeleter(redisClient, logging.NewWithoutTime(out), "test-round")
	deleter.SetHandler(handler)
	return deleter, redisClient, redisServer
}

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
	// waitStopped waits until Execute has returned after the context was cancelled
	waitStopped := func(t *testing.T, wg *sync.WaitGroup) {
		t.Helper()
		stopped := make(chan struct{})
		go func() {
			wg.Wait()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(time.Second * 10):
			t.Fatal("Execute has not stopped after the context was cancelled")
		}
	}
	always := func() bool { return true }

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
		// the failed dequeue ends the round, and the next one, which redisMock does not expect, comes only after
		// waitingTimeout
		delayedDeleter.waitingTimeout = time.Hour
		delayedDeleter.SetHandler(handler)

		redisMock.ExpectLRange(delayedDeleter.queueName, -1, -1).SetVal([]string{
			string(task1Serialized),
		})
		redisMock.ExpectEvalSha(dequeueScript.Hash(), []string{delayedDeleter.queueName}, string(task1Serialized)).
			SetErr(expectedErr)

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

	t.Run("errorHandle drops the task", func(t *testing.T) {
		task := contracts.DeleteTask{
			ScheduledAt: time.Now().Unix(),
			MessageId:   110,
			ChatId:      120,
		}

		handled := make(chan struct{}, 1)
		handler := mocks.NewDeleteHandlerInterface(t)
		handler.On("HandleDeleteTask", mock.Anything).Once().Run(signal(handled)).Return(errors.New("message to delete not found"))

		redisServer := miniredis.RunT(t)
		redisClient := redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    redisServer.Addr(),
		})

		out := make(lineWriter, 16)
		delayedDeleter := NewWelcomeAnonymousMessageDelayedDeleter(redisClient, logging.NewWithoutTime(out), "test-errorHandle")
		delayedDeleter.waitingTimeout = time.Hour
		delayedDeleter.SetHandler(handler)
		delayedDeleter.AddToQueue(&task)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		wg := &sync.WaitGroup{}
		wg.Add(1)
		go delayedDeleter.Execute(ctx, wg)

		waitHandled(t, handled, 1)
		assert.Equal(t, `{"level":"ERROR","msg":"message delete failed","error":"message to delete not found"}`+"\n", out.next(t))
		cancel()
		waitStopped(t, wg)

		assert.Empty(t, out)
		assert.False(t, redisServer.Exists(delayedDeleter.queueName), "the task is dequeued")
	})

	t.Run("errorRead", func(t *testing.T) {
		task := contracts.DeleteTask{
			ScheduledAt: time.Now().Unix(),
			MessageId:   70,
			ChatId:      80,
		}

		handled := make(chan struct{}, 1)
		handler := mocks.NewDeleteHandlerInterface(t)
		handler.On("HandleDeleteTask", mock.Anything).Once().Run(signal(handled)).Return(nil)

		redisClient := redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    miniredis.RunT(t).Addr(),
		})
		// the first read of the queue fails, the next ones work
		var failed atomic.Bool
		redisClient.AddHook(failingCommandHook{name: "lrange", fail: func() bool { return !failed.Swap(true) }})

		out := make(lineWriter, 16)
		delayedDeleter := NewWelcomeAnonymousMessageDelayedDeleter(redisClient, logging.NewWithoutTime(out), "test-errorRead")
		delayedDeleter.waitingTimeout = time.Millisecond * 100
		delayedDeleter.SetHandler(handler)
		delayedDeleter.AddToQueue(&task)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		wg := &sync.WaitGroup{}
		wg.Add(1)
		go delayedDeleter.Execute(ctx, wg)

		assert.Equal(t, `{"level":"ERROR","msg":"delete task not read","error":"lrange failed"}`+"\n", out.next(t))
		// the next round, after waitingTimeout, reads the task again
		waitHandled(t, handled, 1)
		cancel()
		waitStopped(t, wg)

		assert.Empty(t, out, "the task is handled once, and dequeued")
	})

	// Redis reads the queue but does not dequeue: the task stays in the queue
	t.Run("errorDequeue ends the round", func(t *testing.T) {
		task := contracts.DeleteTask{
			ScheduledAt: time.Now().Unix(),
			MessageId:   90,
			ChatId:      100,
		}

		handled := make(chan struct{}, 1)
		handler := mocks.NewDeleteHandlerInterface(t)
		handler.On("HandleDeleteTask", mock.Anything).Once().Run(signal(handled)).Return(nil)

		redisClient := redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    miniredis.RunT(t).Addr(),
		})
		redisClient.AddHook(failingCommandHook{name: "evalsha", fail: always})

		out := make(lineWriter, 16)
		delayedDeleter := NewWelcomeAnonymousMessageDelayedDeleter(redisClient, logging.NewWithoutTime(out), "test-errorDequeueRound")
		delayedDeleter.waitingTimeout = time.Hour
		delayedDeleter.SetHandler(handler)
		delayedDeleter.AddToQueue(&task)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		wg := &sync.WaitGroup{}
		wg.Add(1)
		go delayedDeleter.Execute(ctx, wg)

		waitHandled(t, handled, 1)
		assert.Equal(t, `{"level":"ERROR","msg":"delete task not dequeued","error":"evalsha failed"}`+"\n", out.next(t))
		// the task is handled again only after waitingTimeout, not at once
		cancel()
		waitStopped(t, wg)

		assert.Empty(t, out)
	})

	t.Run("errorDequeue of a task that does not decode", func(t *testing.T) {
		redisClient := redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    miniredis.RunT(t).Addr(),
		})
		redisClient.AddHook(failingCommandHook{name: "evalsha", fail: always})

		out := make(lineWriter, 16)
		delayedDeleter := NewWelcomeAnonymousMessageDelayedDeleter(redisClient, logging.NewWithoutTime(out), "test-errorDequeueUndecoded")
		delayedDeleter.waitingTimeout = time.Hour
		// no task is handled
		delayedDeleter.SetHandler(mocks.NewDeleteHandlerInterface(t))

		err := redisClient.LPush(context.Background(), delayedDeleter.queueName, "serializations-errors").Err()
		assert.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		wg := &sync.WaitGroup{}
		wg.Add(1)
		go delayedDeleter.Execute(ctx, wg)

		assert.Regexp(t, `^\{"level":"WARN","msg":"delete task not decoded, dropped","error":"[^"]+"\}\n$`, out.next(t))
		assert.Equal(t, `{"level":"ERROR","msg":"delete task not dequeued","error":"evalsha failed"}`+"\n", out.next(t))
		cancel()
		waitStopped(t, wg)

		assert.Empty(t, out, "the task is read again only after waitingTimeout")
	})
}

// Two deleters may work the same queue at once, as two instances of telegram-app that overlap: both read the oldest
// task and handle it. Each dequeues the task that it handled only if that task is still the oldest one, so the one
// that comes second does not dequeue the next task, which nobody has handled.
func TestDeleterDequeuesOnlyTheHandledTask(t *testing.T) {
	now := time.Now().Unix()
	taskA := &contracts.DeleteTask{ScheduledAt: now - 2, MessageId: 1, ChatId: 2}
	taskB := &contracts.DeleteTask{ScheduledAt: now - 1, MessageId: 3, ChatId: 4}
	isTask := func(expected *contracts.DeleteTask) any {
		return mock.MatchedBy(func(task *contracts.DeleteTask) bool { return proto.Equal(expected, task) })
	}

	t.Run("the handled task is still the oldest", func(t *testing.T) {
		notDue := &contracts.DeleteTask{ScheduledAt: now + 30, MessageId: 5, ChatId: 6}
		notDueSerialized, _ := proto.Marshal(notDue)

		handler := mocks.NewDeleteHandlerInterface(t)
		handler.On("HandleDeleteTask", isTask(taskA)).Once().Return(nil)
		handler.On("HandleDeleteTask", isTask(taskB)).Once().Return(nil)

		out := &bytes.Buffer{}
		deleter, _, redisServer := newRoundDeleter(t, handler, out)
		deleter.AddToQueue(taskA)
		deleter.AddToQueue(taskB)
		deleter.AddToQueue(notDue)

		assert.Equal(t, time.Second*30, deleter.handleDueTasks(now))

		queue, err := redisServer.List(deleter.queueName)
		assert.NoError(t, err)
		assert.Equal(t, []string{string(notDueSerialized)}, queue, "the handled tasks are dequeued, the task not due is not")
		assert.Empty(t, out.String())
	})

	t.Run("another deleter dequeued it first", func(t *testing.T) {
		handler := mocks.NewDeleteHandlerInterface(t)
		out := &bytes.Buffer{}
		deleter, redisClient, redisServer := newRoundDeleter(t, handler, out)
		// the other deleter dequeues taskA while this one handles it
		handler.On("HandleDeleteTask", isTask(taskA)).Once().Run(func(mock.Arguments) {
			assert.NoError(t, redisClient.RPop(context.Background(), deleter.queueName).Err())
		}).Return(nil)
		handler.On("HandleDeleteTask", isTask(taskB)).Once().Return(nil)
		deleter.AddToQueue(taskA)
		deleter.AddToQueue(taskB)

		assert.Equal(t, deleter.waitingTimeout, deleter.handleDueTasks(now))

		assert.False(t, redisServer.Exists(deleter.queueName), "taskB is handled and dequeued too")
		assert.Equal(t, `{"level":"DEBUG","msg":"delete task dequeued by another deleter"}`+"\n", out.String())
	})

	t.Run("another deleter dequeued the last task first", func(t *testing.T) {
		handler := mocks.NewDeleteHandlerInterface(t)
		out := &bytes.Buffer{}
		deleter, redisClient, redisServer := newRoundDeleter(t, handler, out)
		handler.On("HandleDeleteTask", isTask(taskA)).Once().Run(func(mock.Arguments) {
			assert.NoError(t, redisClient.RPop(context.Background(), deleter.queueName).Err())
		}).Return(nil)
		deleter.AddToQueue(taskA)

		assert.Equal(t, deleter.waitingTimeout, deleter.handleDueTasks(now))

		assert.False(t, redisServer.Exists(deleter.queueName))
		assert.Equal(t, `{"level":"DEBUG","msg":"delete task dequeued by another deleter"}`+"\n", out.String(),
			"an empty queue is no failure to dequeue")
	})
}

// The deleter waits for a task that is not due yet, but no longer than waitingTimeout, and reads the queue again
// then. A task of a time far ahead, which nothing writes, overflowed the wait into one that is negative: a round at
// once, again and again, with no record.
func TestDeleterWaitsNoLongerThanWaitingTimeout(t *testing.T) {
	now := time.Now().Unix()
	for _, test := range []struct {
		name           string
		scheduledAt    int64
		waitingTimeout time.Duration
		expected       time.Duration
	}{
		{"due in a second", now + 1, time.Minute, time.Second},
		{"due in waitingTimeout", now + 60, time.Minute, time.Minute},
		{"due a second after waitingTimeout", now + 61, time.Minute, time.Minute},
		{"due in an hour", now + 3600, time.Minute, time.Minute},
		{"time far ahead", math.MaxInt64, time.Minute, time.Minute},
		{"waitingTimeout under a second", now + 1, time.Millisecond * 100, time.Millisecond * 100},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := &bytes.Buffer{}
			// no task is handled
			deleter, _, redisServer := newRoundDeleter(t, mocks.NewDeleteHandlerInterface(t), out)
			deleter.waitingTimeout = test.waitingTimeout
			deleter.AddToQueue(&contracts.DeleteTask{ScheduledAt: test.scheduledAt, MessageId: 7, ChatId: 8})

			assert.Equal(t, test.expected, deleter.handleDueTasks(now))

			assert.True(t, redisServer.Exists(deleter.queueName), "the task stays in the queue")
			assert.Empty(t, out.String())
		})
	}
}
