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

// dequeueScript removes the oldest task of the queue KEYS[1] only if it is still ARGV[1], the task that the deleter
// read, and returns 1; it returns 0 when another deleter of the queue (a second instance of the service) has
// dequeued that task first. The check and the removal are atomic, so a deleter never dequeues a task that nobody
// has handled.
var dequeueScript = redis.NewScript(`
if redis.call("LINDEX", KEYS[1], -1) == ARGV[1] then
	redis.call("RPOP", KEYS[1])
	return 1
end
return 0
`)

type Deleter struct {
	handler        contracts.DeleteHandlerInterface
	redis          redis.UniversalClient
	log            *slog.Logger
	queueName      string
	waitingTimeout time.Duration
}

// NewWelcomeAnonymousMessageDelayedDeleter makes the deleter of the queue name. It logs to log a task that it
// fails to queue, to read, to dequeue or to handle (ERROR: the message is not deleted, or deleted again), a task
// that does not decode (WARN: it is dropped), and a task that another deleter of the queue dequeued first (DEBUG).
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
// wait before the next round: until the next task is due but no longer than waitingTimeout, or waitingTimeout
// when the queue is empty or a call to Redis fails. A task is dequeued once it is handled or dropped, if it is
// still the oldest one: another deleter of the queue that read it too may have dequeued it first, which is no
// failure. A failed dequeue ends the round, so the task is handled again only in the next one.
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
			return deleter.waitFor(task.GetScheduledAt() - now)
		} else {
			deleter.logError("message delete failed", deleter.handler.HandleDeleteTask(task))
		}

		dequeued, err := dequeueScript.Run(
			context.Background(), deleter.redis, []string{deleter.queueName}, tasksSerialized[0],
		).Bool()
		if err != nil {
			deleter.log.Error("delete task not dequeued", "error", err)
			return deleter.waitingTimeout
		}
		if !dequeued {
			deleter.log.Debug("delete task dequeued by another deleter")
		}
	}
}

// waitFor returns how long to wait for a task due in seconds (more than 0), but no longer than waitingTimeout, so
// that the queue is read again at least that often. A task of a time far ahead, which nothing writes, does not
// overflow the Duration into a wait that is negative, with which Execute would run round after round at once.
func (deleter *Deleter) waitFor(seconds int64) time.Duration {
	if seconds > int64(deleter.waitingTimeout/time.Second) {
		return deleter.waitingTimeout
	}
	return time.Duration(seconds) * time.Second
}

func (deleter *Deleter) logError(msg string, err error) {
	if err != nil {
		deleter.log.Error(msg, "error", err)
	}
}
