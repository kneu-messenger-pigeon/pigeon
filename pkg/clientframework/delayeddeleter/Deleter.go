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
// fails to queue, to read, to dequeue or to handle (ERROR: the message is not deleted, or deleted again), and a
// task that does not decode (WARN: it is dropped).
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
	for {
		waitTime := deleter.handleDueTasks(time.Now().Unix())

		select {
		case <-ctx.Done():

			wg.Done()
			return
		case <-time.After(waitTime):
		}
	}
}

// handleDueTasks handles the tasks of the queue that are due at now, from the oldest, and returns how long to
// wait before the next round: until the next task is due, or waitingTimeout when the queue is empty or a call to
// Redis fails. A task is dequeued once it is handled or dropped; a failed dequeue ends the round, so the task is
// handled again only in the next one.
func (deleter *Deleter) handleDueTasks(now int64) time.Duration {
	for {
		tasksSerialized, err := deleter.redis.LRange(context.Background(), deleter.queueName, -1, -1).Result()
		if err != nil {
			deleter.log.Error("delete task not read", "error", err)
			return deleter.waitingTimeout
		}
		if len(tasksSerialized) == 0 {
			return deleter.waitingTimeout
		}

		task := &contracts.DeleteTask{}
		if err = proto.Unmarshal([]byte(tasksSerialized[0]), task); err != nil {
			deleter.log.Warn("delete task not decoded, dropped", "error", err)
		} else if task.GetScheduledAt() > now {
			return time.Duration(task.GetScheduledAt()-now) * time.Second
		} else {
			deleter.logError("message delete failed", deleter.handler.HandleDeleteTask(task))
		}

		if err = deleter.redis.RPop(context.Background(), deleter.queueName).Err(); err != nil {
			deleter.log.Error("delete task not dequeued", "error", err)
			return deleter.waitingTimeout
		}
	}
}

func (deleter *Deleter) logError(msg string, err error) {
	if err != nil {
		deleter.log.Error(msg, "error", err)
	}
}
