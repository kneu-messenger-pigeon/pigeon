package delayeddeleter

import (
	"context"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"
	"log/slog"
	"sync"
	"time"
)

const defaultWaitingTimeout = time.Minute

type Deleter struct {
	handler        contracts.DeleteHandlerInterface
	redis          redis.UniversalClient
	log            *slog.Logger
	queueName      string
	waitingTimeout time.Duration
}

// NewWelcomeAnonymousMessageDelayedDeleter makes the deleter of the queue name. It logs to log a task that it
// fails to queue, to dequeue or to handle (ERROR: the message is not deleted, or deleted again), and a task
// that does not decode (WARN: it is dropped).
func NewWelcomeAnonymousMessageDelayedDeleter(redis redis.UniversalClient, log *slog.Logger, name string) *Deleter {
	return &Deleter{
		redis:          redis,
		log:            log,
		queueName:      "deleter_queue_" + name,
		waitingTimeout: defaultWaitingTimeout,
	}
}

func (deleter *Deleter) AddToQueue(messageDeleteTask *contracts.DeleteTask) {
	taskSerialized, _ := proto.Marshal(messageDeleteTask)
	err := deleter.redis.LPush(context.Background(), deleter.queueName, taskSerialized).Err()
	deleter.logError("delete task not queued", err)
}

func (deleter *Deleter) SetHandler(handler contracts.DeleteHandlerInterface) {
	deleter.handler = handler
}

func (deleter *Deleter) Execute(ctx context.Context, wg *sync.WaitGroup) {
	var waitTime time.Duration
	var now int64
	var nextTask contracts.DeleteTask
	var taskSerialized []byte
	var nextTasksSerialized []string
	var unmarshalErr error
	var handlerErr error
	var dequeueErr error

	dequeue := func() {
		dequeueErr = deleter.redis.RPop(context.Background(), deleter.queueName).Err()
		deleter.logError("delete task not dequeued", dequeueErr)
	}

	var readNextTask func()
	readNextTask = func() {
		nextTask.Reset()
		nextTasksSerialized = deleter.redis.LRange(context.Background(), deleter.queueName, -1, -1).Val()
		if len(nextTasksSerialized) > 0 {
			taskSerialized = []byte(nextTasksSerialized[0])
			unmarshalErr = proto.Unmarshal(taskSerialized, &nextTask)
			if unmarshalErr != nil {
				deleter.log.Warn("delete task not decoded, dropped", "error", unmarshalErr)
				dequeue()
				readNextTask()
			}
		}
	}

	for {
		now = time.Now().Unix()
		readNextTask()
		for nextTask.GetScheduledAt() != 0 && nextTask.GetScheduledAt() <= now {
			handlerErr = deleter.handler.HandleDeleteTask(&nextTask)
			deleter.logError("message delete failed", handlerErr)
			dequeue()
			readNextTask()
		}

		if nextTask.ScheduledAt > now {
			waitTime = time.Duration(nextTask.GetScheduledAt()-now) * time.Second
		} else {
			waitTime = deleter.waitingTimeout
		}

		select {
		case <-ctx.Done():

			wg.Done()
			return
		case <-time.After(waitTime):
		}
	}
}

func (deleter *Deleter) logError(msg string, err error) {
	if err != nil {
		deleter.log.Error(msg, "error", err)
	}
}
