package writer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
	"log/slog"
	"sync"
	"time"
)

const DefaultScoresChangesFeedWriterCheckInterval = time.Second * 2

const DefaultScoresChangesFeedWriterWaitingTimeout = time.Hour

// ScoreChangesOutboxKey is the Redis stream to which ScoreWriter.lua adds each score change, in the
// same atomic step as it writes the change to the projection. The feed writer deletes an entry once
// its event is in the scores changes feed. So a change that the process had not written to the feed
// when it stopped, even killed, is written after the restart: delivered at least once, not at most.
const ScoreChangesOutboxKey = "scores_changes_outbox"

// outboxReadCount is how many outbox entries one read of restore takes.
var outboxReadCount int64 = 1000

type ScoresChangesFeedWriterInterface interface {
	execute(ctx context.Context)
	addToQueue(changedEvent events.ScoreChangedEvent, outboxId string)
}

type ScoresChangesFeedWriter struct {
	log                *slog.Logger
	writer             events.WriterInterface
	redis              redis.UniversalClient
	checkInterval      time.Duration
	readyQueue         eventQueueMutex
	waitingQueue       eventQueueMutex
	lessonExistChecker LessonExistCheckerInterface
}

// queuedEvent is a change event and the ID of its outbox entry.
type queuedEvent struct {
	events.ScoreChangedEvent
	outboxId string
}

type eventQueueMutex struct {
	queue []*queuedEvent
	mutex sync.Mutex
}

func NewScoresChangesFeedWriter(
	log *slog.Logger, writer events.WriterInterface, lessonExistChecker LessonExistCheckerInterface, redis redis.UniversalClient,
) *ScoresChangesFeedWriter {
	return &ScoresChangesFeedWriter{
		log:                log,
		writer:             writer,
		redis:              redis,
		checkInterval:      DefaultScoresChangesFeedWriterCheckInterval,
		readyQueue:         eventQueueMutex{queue: make([]*queuedEvent, 0)},
		waitingQueue:       eventQueueMutex{queue: make([]*queuedEvent, 0)},
		lessonExistChecker: lessonExistChecker,
	}
}

// restore queues the change events of the outbox, oldest first: those that were not written to the
// feed before the process stopped. Call it before the connectors start, so that no event is queued twice.
func (writer *ScoresChangesFeedWriter) restore(ctx context.Context) error {
	restored := 0
	for start := "-"; ; {
		entries, err := writer.redis.XRangeN(ctx, ScoreChangesOutboxKey, start, "+", outboxReadCount).Result()
		if err != nil {
			return fmt.Errorf("failed to read the outbox of the scores changes feed: %w", err)
		}

		for _, entry := range entries {
			event, err := decodeOutboxEntry(entry)
			if err != nil {
				// it would fail after every restart: drop it, with what it holds in the log
				writer.log.Warn("outbox entry dropped", "entry_id", entry.ID, "error", err, "values", entry.Values)
				_ = writer.redis.XDel(ctx, ScoreChangesOutboxKey, entry.ID).Err()
				continue
			}
			writer.enqueue(&queuedEvent{ScoreChangedEvent: event, outboxId: entry.ID})
			restored++
		}

		if int64(len(entries)) < outboxReadCount {
			break
		}
		start = "(" + entries[len(entries)-1].ID
	}

	if restored != 0 {
		writer.log.Info("score changes restored from the outbox", "changes", restored)
	}
	return nil
}

// decodeOutboxEntry makes the change event of an outbox entry, as ScoreWriter.write makes it.
func decodeOutboxEntry(entry redis.XMessage) (events.ScoreChangedEvent, error) {
	eventJson, _ := entry.Values["event"].(string)
	storedJson, _ := entry.Values["stored"].(string)

	var scoreEvent events.ScoreEvent
	var storedValues []string
	err := json.Unmarshal([]byte(eventJson), &scoreEvent)
	if err == nil {
		err = json.Unmarshal([]byte(storedJson), &storedValues)
	}
	if err == nil && len(storedValues) != len(scoreEvent.Parts) {
		err = fmt.Errorf("%d stored values for %d halves", len(storedValues), len(scoreEvent.Parts))
	}

	var changes []events.ScorePartChange
	if err == nil {
		changes = scoreChanges(scoreEvent.Parts, storedValues)
	}
	if err == nil && len(changes) == 0 {
		err = errors.New("no half changed")
	}

	return events.ScoreChangedEvent{ScoreHeader: scoreEvent.ScoreHeader, Parts: changes}, err
}

func (writer *ScoresChangesFeedWriter) execute(ctx context.Context) {
	ticker := time.NewTicker(writer.checkInterval)

	continueLoop := true
	for continueLoop {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			// the events still waiting for their lesson stay in the outbox: restore queues them after a restart
			continueLoop = false
		}

		writer.checkWaiting()
		writer.writeEvents()
	}

	ticker.Stop()
}

func (writer *ScoresChangesFeedWriter) writeEvents() {
	// addToQueue appends to the ready queue from the connector goroutines, so read it under the lock.
	// Appends never touch the first queueLength elements and only this goroutine removes them,
	// so the snapshot stays valid after unlocking.
	writer.readyQueue.mutex.Lock()
	queue := writer.readyQueue.queue
	writer.readyQueue.mutex.Unlock()

	queueLength := len(queue)
	if queueLength == 0 {
		return
	}

	var payload []byte
	messages := make([]kafka.Message, queueLength)
	outboxIds := make([]string, queueLength)
	for i := 0; i < queueLength; i++ {
		payload, _ = json.Marshal(&queue[i].ScoreChangedEvent)
		messages[i] = kafka.Message{
			Key:   queue[i].GetMessageKey(),
			Value: payload,
		}
		outboxIds[i] = queue[i].outboxId
	}

	err := writer.writer.WriteMessages(context.Background(), messages...)
	if err != nil {
		// they stay in the queue: the next tick writes them again
		writer.log.Error("score changes write failed", "changes", queueLength, "error", err)
		return
	}
	writer.log.Debug("score changes written", "changes", queueLength)

	writer.readyQueue.sliceLeft(queueLength)
	// an entry left in the outbox is written to the feed again after a restart: a repeated notification, not a lost one
	err = writer.redis.XDel(context.Background(), ScoreChangesOutboxKey, outboxIds...).Err()
	if err != nil {
		writer.log.Warn("written score changes not deleted from the outbox", "changes", queueLength, "error", err)
	}
}

func (writer *ScoresChangesFeedWriter) isEventReady(event *queuedEvent) bool {
	return writer.lessonExistChecker.Exists(event.Year, event.Semester, event.DisciplineId, event.LessonId)
}

func (writer *ScoresChangesFeedWriter) checkWaiting() {
	// addToQueue appends to the waiting queue from the connector goroutines,
	// so hold its lock while the queue is scanned and compacted.
	writer.waitingQueue.mutex.Lock()
	defer writer.waitingQueue.mutex.Unlock()

	if len(writer.waitingQueue.queue) == 0 {
		return
	}

	syncAtDeadline := time.Now().Add(-DefaultScoresChangesFeedWriterWaitingTimeout)

	var event *queuedEvent
	queueLength := len(writer.waitingQueue.queue)

	writer.readyQueue.mutex.Lock()
	for i := 0; i < queueLength; i++ {
		event = writer.waitingQueue.queue[i]
		if event != nil {
			if writer.isEventReady(event) || event.SyncedAt.Before(syncAtDeadline) {
				writer.readyQueue.queue = append(writer.readyQueue.queue, event)
				writer.waitingQueue.queue[i] = nil
			}
		}
	}
	writer.readyQueue.mutex.Unlock()

	lastNullIndex := -1
	for i := 0; i < queueLength; i++ {
		if writer.waitingQueue.queue[i] == nil {
			lastNullIndex = i
		} else {
			break
		}
	}

	if lastNullIndex >= 0 {
		// sliceLeft would lock the mutex that is already held here
		writer.waitingQueue.queue = writer.waitingQueue.queue[lastNullIndex+1:]
	}
}

// addToQueue queues the change event that ScoreWriter has just written, with the ID of its outbox entry.
func (writer *ScoresChangesFeedWriter) addToQueue(changedEvent events.ScoreChangedEvent, outboxId string) {
	writer.enqueue(&queuedEvent{ScoreChangedEvent: changedEvent, outboxId: outboxId})

	// The counters count changed halves, as they did when each event carried one half,
	// so that grouping the halves does not change what they measure.
	// A restored event is not counted again.
	if changedEvent.ScoreSource == events.Realtime {
		realtimeScoresChangesCount.Add(len(changedEvent.Parts))
	} else if changedEvent.ScoreSource == events.Secondary {
		secondaryScoresChangesCount.Add(len(changedEvent.Parts))
	}
}

func (writer *ScoresChangesFeedWriter) enqueue(event *queuedEvent) {
	if writer.isEventReady(event) {
		writer.readyQueue.append(event)
	} else {
		writer.waitingQueue.append(event)
	}
}

func (queue *eventQueueMutex) append(event *queuedEvent) {
	queue.mutex.Lock()
	queue.queue = append(queue.queue, event)
	queue.mutex.Unlock()
}

func (queue *eventQueueMutex) sliceLeft(leftIndex int) {
	queue.mutex.Lock()
	queue.queue = queue.queue[leftIndex:len(queue.queue)]
	queue.mutex.Unlock()
}
