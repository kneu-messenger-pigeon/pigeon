package writer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/alicebob/miniredis/v2"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"testing"
	"time"
)

func TestScoresChangesFeedWriterAddToQueue(t *testing.T) {
	t.Run("sourceRealtime", func(t *testing.T) {
		scoreEvent := events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{ScoreSource: events.Realtime},
			Parts: []events.ScorePartChange{
				{ScorePart: events.ScorePart{LessonPart: 1}},
				{ScorePart: events.ScorePart{LessonPart: 2}},
			},
		}

		lessonExistChecker := NewMockLessonExistCheckerInterface(t)
		lessonExistChecker.On(
			"Exists",
			scoreEvent.Year, scoreEvent.Semester,
			scoreEvent.DisciplineId, scoreEvent.LessonId,
		).Return(true)

		scoresChangesFeedWriter := ScoresChangesFeedWriter{
			lessonExistChecker: lessonExistChecker,
		}
		// the counter is a package-level metric: check the increment, not the absolute value (go test -count > 1)
		countBefore := realtimeScoresChangesCount.Get()
		scoresChangesFeedWriter.addToQueue(scoreEvent, "1-1")

		assert.Equal(t, []*queuedEvent{{ScoreChangedEvent: scoreEvent, outboxId: "1-1"}}, scoresChangesFeedWriter.readyQueue.queue)
		// one event, but two changed halves
		assert.Equal(t, countBefore+2, realtimeScoresChangesCount.Get())
	})

	t.Run("sourceSecondary", func(t *testing.T) {
		scoreEvent := events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{ScoreSource: events.Secondary},
			Parts: []events.ScorePartChange{
				{ScorePart: events.ScorePart{LessonPart: 2}},
			},
		}

		lessonExistChecker := NewMockLessonExistCheckerInterface(t)
		lessonExistChecker.On(
			"Exists",
			scoreEvent.Year, scoreEvent.Semester,
			scoreEvent.DisciplineId, scoreEvent.LessonId,
		).Return(true)

		scoresChangesFeedWriter := ScoresChangesFeedWriter{
			lessonExistChecker: lessonExistChecker,
		}
		// the counter is a package-level metric: check the increment, not the absolute value (go test -count > 1)
		countBefore := secondaryScoresChangesCount.Get()
		scoresChangesFeedWriter.addToQueue(scoreEvent, "1-2")

		assert.Equal(t, 1, len(scoresChangesFeedWriter.readyQueue.queue))
		assert.Equal(t, countBefore+1, secondaryScoresChangesCount.Get())
	})
}

func TestScoresChangesFeedWriter(t *testing.T) {
	matchContext := mock.MatchedBy(func(ctx context.Context) bool { return true })

	testWriteFeed := func(t *testing.T, withWaiting bool) {
		out := &bytes.Buffer{}

		expectedEvent := events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{
				StudentId:    123,
				LessonId:     150,
				DisciplineId: 234,
				Year:         2028,
				Semester:     1,
				ScoreSource:  events.Realtime,
				SyncedAt:     time.Date(2028, time.Month(11), 18, 14, 35, 13, 0, time.Local),
			},
			Parts: []events.ScorePartChange{
				{
					ScorePart: events.ScorePart{
						Id:         112233,
						LessonPart: 1,
						ScoreValue: events.ScoreValue{
							Value:     2.5,
							IsAbsent:  false,
							IsDeleted: false,
						},
						UpdatedAt: time.Date(2028, time.Month(11), 18, 14, 30, 40, 0, time.Local),
					},
					Previous: events.ScoreValue{
						Value:     0,
						IsAbsent:  false,
						IsDeleted: true,
					},
				},
				{
					ScorePart: events.ScorePart{
						Id:         112234,
						LessonPart: 2,
						ScoreValue: events.ScoreValue{
							Value:     0,
							IsAbsent:  true,
							IsDeleted: false,
						},
						UpdatedAt: time.Date(2028, time.Month(11), 18, 14, 30, 41, 0, time.Local),
					},
					Previous: events.ScoreValue{
						Value:     3,
						IsAbsent:  false,
						IsDeleted: false,
					},
				},
			},
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		receivedEvents := make(chan events.ScoreChangedEvent, 5)

		expectedEventMessage := func(message kafka.Message) bool {
			assert.Equal(t, events.ScoreChangedEventName, events.GetEventName(message.Key))

			// the payload is the grouped event: the halves are in Parts, not at the top level
			var payload map[string]any
			_ = json.Unmarshal(message.Value, &payload)
			assert.Contains(t, payload, "Parts")
			assert.NotContains(t, payload, "LessonPart")
			assert.NotContains(t, payload, "Previous")

			var actualEvent events.ScoreChangedEvent
			_ = json.Unmarshal(message.Value, &actualEvent)
			receivedEvents <- actualEvent
			return true
		}

		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", matchContext, mock.MatchedBy(expectedEventMessage)).Return(nil)

		lessonExistChecker := NewMockLessonExistCheckerInterface(t)
		lessonExistChecker.On(
			"Exists",
			expectedEvent.Year, expectedEvent.Semester,
			expectedEvent.DisciplineId, expectedEvent.LessonId,
		).Return(true)

		// should not be written to Kafka while the writer is running: its lesson does not exist
		notExistsLessonScoreEvent := events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{
				LessonId: 112233,
				SyncedAt: time.Now().UTC(),
			},
			Parts: []events.ScorePartChange{
				{
					ScorePart: events.ScorePart{
						LessonPart: 1,
						UpdatedAt:  time.Date(2024, time.Month(3), 5, 14, 30, 40, 0, time.Local),
					},
				},
			},
		}

		// receives a value when the lesson of notExistsLessonScoreEvent is checked (if the previous one is consumed)
		notExistsLessonChecked := make(chan struct{}, 1)
		if withWaiting {
			lessonExistChecker.On(
				"Exists",
				notExistsLessonScoreEvent.Year, notExistsLessonScoreEvent.Semester,
				notExistsLessonScoreEvent.DisciplineId, notExistsLessonScoreEvent.LessonId,
			).Return(func(year int, semester uint8, disciplineId uint, lessonId uint) bool {
				select {
				case notExistsLessonChecked <- struct{}{}:
				default:
				}
				return false
			})
		}

		redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
		expectedEventOutboxId := addOutboxEntry(t, redisClient)
		notExistsLessonOutboxId := addOutboxEntry(t, redisClient)

		scoresChangesFeedWriter := NewScoresChangesFeedWriter(logging.NewWithoutTime(out), writer, lessonExistChecker, redisClient)
		scoresChangesFeedWriter.checkInterval = time.Millisecond * 10

		executeDone := make(chan struct{})
		go func() {
			scoresChangesFeedWriter.execute(ctx)
			close(executeDone)
		}()

		scoresChangesFeedWriter.addToQueue(expectedEvent, expectedEventOutboxId)
		if withWaiting {
			scoresChangesFeedWriter.addToQueue(notExistsLessonScoreEvent, notExistsLessonOutboxId)
		}

		// Timeouts only guard against a hang: every wait below is for an event that must happen.
		timeout := time.After(time.Second * 10)

		// the ready event is written by a periodic check, while the writer is running
		var firstReceivedEvent events.ScoreChangedEvent
		select {
		case <-timeout:
			t.Fatal("timeout waiting for the first event")
		case firstReceivedEvent = <-receivedEvents:
		}
		assert.Equal(t, expectedEvent, firstReceivedEvent)

		if withWaiting {
			// drop the signal of the check made by addToQueue, then wait for a periodic check that started
			// after the first event was received, so the iteration that wrote it has completed
			<-notExistsLessonChecked
			select {
			case <-timeout:
				t.Fatal("timeout waiting for a periodic check of the waiting event")
			case <-notExistsLessonChecked:
			}

			assert.Equal(t, 1, lockedQueueLen(&scoresChangesFeedWriter.waitingQueue))
			assert.Equal(t, 0, lockedQueueLen(&scoresChangesFeedWriter.readyQueue))
			writer.AssertNumberOfCalls(t, "WriteMessages", 1)
		}

		// stopping the writer leaves the waiting event in the outbox, for restore after the restart
		cancel()
		select {
		case <-timeout:
			t.Fatal("timeout waiting for the writer to stop")
		case <-executeDone:
		}

		assert.Empty(t, receivedEvents)
		assert.Empty(t, scoresChangesFeedWriter.readyQueue.queue)
		writer.AssertNumberOfCalls(t, "WriteMessages", 1)

		// the written event is deleted from the outbox; the waiting one, added to the queue or not, stays
		assert.Equal(t, []string{notExistsLessonOutboxId}, outboxIds(t, redisClient))
		if withWaiting {
			assert.Equal(t, []*queuedEvent{{ScoreChangedEvent: notExistsLessonScoreEvent, outboxId: notExistsLessonOutboxId}}, scoresChangesFeedWriter.waitingQueue.queue)
		} else {
			assert.Empty(t, scoresChangesFeedWriter.waitingQueue.queue)
		}
	}

	t.Run("writeFeed-without-waiting", func(t *testing.T) {
		testWriteFeed(t, false)
	})

	t.Run("writeFeed-with-waiting", func(t *testing.T) {
		testWriteFeed(t, true)
	})

	t.Run("writeFeed - error write to Kafka", func(t *testing.T) {
		expectedError := errors.New("expected error")
		expectedEvent := events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{
				StudentId:    123,
				LessonId:     150,
				DisciplineId: 234,
				Year:         2028,
				Semester:     1,
				SyncedAt:     time.Date(2028, time.Month(11), 18, 14, 35, 13, 0, time.Local),
			},
			Parts: []events.ScorePartChange{
				{
					ScorePart: events.ScorePart{
						Id:         112233,
						LessonPart: 1,
						ScoreValue: events.ScoreValue{
							Value:     2.5,
							IsAbsent:  false,
							IsDeleted: false,
						},
						UpdatedAt: time.Date(2028, time.Month(11), 18, 14, 30, 40, 0, time.Local),
					},
					Previous: events.ScoreValue{
						Value:     0,
						IsAbsent:  false,
						IsDeleted: true,
					},
				},
			},
		}

		out := &bytes.Buffer{}
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond*10)
		var savedQueue []*queuedEvent

		lessonExistChecker := NewMockLessonExistCheckerInterface(t)
		lessonExistChecker.On(
			"Exists",
			expectedEvent.Year, expectedEvent.Semester,
			expectedEvent.DisciplineId, expectedEvent.LessonId,
		).Return(true)

		writer := mocks.NewWriterInterface(t)
		redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
		outboxId := addOutboxEntry(t, redisClient)
		scoresChangesFeedWriter := NewScoresChangesFeedWriter(logging.NewWithoutTime(out), writer, lessonExistChecker, redisClient)
		scoresChangesFeedWriter.checkInterval = time.Millisecond * 300

		expectedEventMessage := func(message kafka.Message) bool {
			if ctx.Err() != nil {
				savedQueue = make([]*queuedEvent, len(scoresChangesFeedWriter.readyQueue.queue))
				copy(savedQueue, scoresChangesFeedWriter.readyQueue.queue)
				scoresChangesFeedWriter.readyQueue.queue = make([]*queuedEvent, 0)
			}

			cancel()
			var actualEvent events.ScoreChangedEvent

			_ = json.Unmarshal(message.Value, &actualEvent)

			return assert.Equal(t, events.ScoreChangedEventName, events.GetEventName(actualEvent.GetMessageKey())) &&
				assert.Equal(t, expectedEvent, actualEvent)
		}
		writer.On("WriteMessages", matchContext, mock.MatchedBy(expectedEventMessage)).Return(expectedError)

		scoresChangesFeedWriter.addToQueue(expectedEvent, outboxId)
		scoresChangesFeedWriter.execute(ctx)
		<-ctx.Done()

		assert.Equal(t, []*queuedEvent{{ScoreChangedEvent: expectedEvent, outboxId: outboxId}}, savedQueue)
		assert.Equal(t, `{"level":"ERROR","msg":"score changes write failed","changes":1,"error":"expected error"}`+"\n", out.String())
		// not written: kept in the outbox
		assert.Equal(t, []string{outboxId}, outboxIds(t, redisClient))
	})

	t.Run("writeFeed - error delete from the outbox", func(t *testing.T) {
		writer := mocks.NewWriterInterface(t)
		writer.On("WriteMessages", matchContext, mock.Anything).Return(nil).Once()
		redisServer := miniredis.RunT(t)
		redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
		out := &bytes.Buffer{}

		scoresChangesFeedWriter := NewScoresChangesFeedWriter(logging.NewWithoutTime(out), writer, nil, redisClient)
		scoresChangesFeedWriter.readyQueue.append(&queuedEvent{outboxId: "1-1"})
		redisServer.Close()

		scoresChangesFeedWriter.writeEvents()

		assert.Regexp(t,
			`^\{"level":"DEBUG","msg":"score changes written","changes":1\}\n`+
				`\{"level":"WARN","msg":"written score changes not deleted from the outbox","changes":1,"error":"[^"]+"\}\n$`,
			out.String(),
		)
		// written to Kafka: not written again by this process
		assert.Empty(t, scoresChangesFeedWriter.readyQueue.queue)
	})
}

func TestScoresChangesFeedWriterCheckWaiting(t *testing.T) {
	waitingEvent := func(lessonId uint, syncedAt time.Time) *queuedEvent {
		return &queuedEvent{
			ScoreChangedEvent: events.ScoreChangedEvent{ScoreHeader: events.ScoreHeader{LessonId: lessonId, SyncedAt: syncedAt}},
			outboxId:          fmt.Sprintf("1-%d", lessonId),
		}
	}
	stillWaiting := waitingEvent(1, time.Now())
	lessonCreated := waitingEvent(2, time.Now())
	timedOut := waitingEvent(3, time.Now().Add(-DefaultScoresChangesFeedWriterWaitingTimeout-time.Minute))

	lessonExistChecker := NewMockLessonExistCheckerInterface(t)
	lessonExistChecker.On("Exists", 0, uint8(0), uint(0), uint(1)).Return(false)
	lessonExistChecker.On("Exists", 0, uint8(0), uint(0), uint(2)).Return(true)
	lessonExistChecker.On("Exists", 0, uint8(0), uint(0), uint(3)).Return(false)

	feedWriter := NewScoresChangesFeedWriter(logging.NewWithoutTime(&bytes.Buffer{}), nil, lessonExistChecker, nil)
	feedWriter.waitingQueue.queue = []*queuedEvent{timedOut, stillWaiting, lessonCreated}

	feedWriter.checkWaiting()

	// written after an hour even without its lesson, or once the lesson is there
	assert.Equal(t, []*queuedEvent{timedOut, lessonCreated}, feedWriter.readyQueue.queue)
	// the leading gap is cut, the one after a waiting event stays until the events before it go
	assert.Equal(t, []*queuedEvent{stillWaiting, nil}, feedWriter.waitingQueue.queue)

	feedWriter.checkWaiting()

	assert.Equal(t, []*queuedEvent{stillWaiting, nil}, feedWriter.waitingQueue.queue)
	assert.Len(t, feedWriter.readyQueue.queue, 2)
}

func TestScoresChangesFeedWriterRestore(t *testing.T) {
	header := events.ScoreHeader{
		StudentId:    123,
		LessonId:     150,
		DisciplineId: 234,
		Year:         2028,
		Semester:     1,
		ScoreSource:  events.Realtime,
		SyncedAt:     time.Date(2028, time.Month(11), 18, 14, 35, 13, 0, time.Local),
	}
	part := func(lessonPart uint8, value float32) events.ScorePart {
		return events.ScorePart{
			Id:         112230 + uint(lessonPart),
			LessonPart: lessonPart,
			ScoreValue: events.ScoreValue{Value: value},
			UpdatedAt:  time.Date(2028, time.Month(11), 18, 14, 30, 40, 0, time.Local),
		}
	}

	t.Run("after a crash, the changes ScoreWriter wrote are queued again", func(t *testing.T) {
		redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
		lessonExistChecker := NewMockLessonExistCheckerInterface(t)
		lessonExistChecker.On("Exists", 2028, uint8(1), uint(234), uint(150)).Return(true)
		lessonExistChecker.On("Exists", 2028, uint8(1), uint(234), uint(151)).Return(false)

		// the process that wrote the changes is killed before it writes them to the feed
		crashed := NewScoresChangesFeedWriter(logging.NewWithoutTime(&bytes.Buffer{}), nil, lessonExistChecker, redisClient)
		scoreWriter := &ScoreWriter{scoresChangesFeedWriter: crashed}
		scoreWriter.setRedis(redisClient)

		first := events.ScoreEvent{ScoreHeader: header, Parts: []events.ScorePart{part(1, 2.5), part(2, 4)}}
		assert.NoError(t, scoreWriter.write(&first))
		edited := events.ScoreEvent{ScoreHeader: header, Parts: []events.ScorePart{part(1, 2.5), part(2, 5)}}
		assert.NoError(t, scoreWriter.write(&edited))
		waitingHeader := header
		waitingHeader.LessonId = 151
		waiting := events.ScoreEvent{ScoreHeader: waitingHeader, Parts: []events.ScorePart{part(1, 3)}}
		assert.NoError(t, scoreWriter.write(&waiting))
		// a repeated read, as Kafka delivers again after the restart: no change, no entry
		assert.NoError(t, scoreWriter.write(&edited))

		out := &bytes.Buffer{}
		restarted := NewScoresChangesFeedWriter(logging.NewWithoutTime(out), nil, lessonExistChecker, redisClient)
		assert.NoError(t, restarted.restore(context.Background()))

		ids := outboxIds(t, redisClient)
		assert.Len(t, ids, 3)
		assert.Equal(t, crashed.readyQueue.queue, restarted.readyQueue.queue)
		assert.Equal(t, crashed.waitingQueue.queue, restarted.waitingQueue.queue)
		assert.Equal(t, []*queuedEvent{
			{
				ScoreChangedEvent: events.ScoreChangedEvent{ScoreHeader: header, Parts: []events.ScorePartChange{
					{ScorePart: first.Parts[0], Previous: events.ScoreValue{IsDeleted: true}},
					{ScorePart: first.Parts[1], Previous: events.ScoreValue{IsDeleted: true}},
				}},
				outboxId: ids[0],
			},
			{
				ScoreChangedEvent: events.ScoreChangedEvent{ScoreHeader: header, Parts: []events.ScorePartChange{
					{ScorePart: edited.Parts[1], Previous: events.ScoreValue{Value: 4}},
				}},
				outboxId: ids[1],
			},
		}, restarted.readyQueue.queue)
		assert.Equal(t, []*queuedEvent{
			{
				ScoreChangedEvent: events.ScoreChangedEvent{ScoreHeader: waitingHeader, Parts: []events.ScorePartChange{
					{ScorePart: waiting.Parts[0], Previous: events.ScoreValue{IsDeleted: true}},
				}},
				outboxId: ids[2],
			},
		}, restarted.waitingQueue.queue)
		assert.Equal(t, `{"level":"INFO","msg":"score changes restored from the outbox","changes":3}`+"\n", out.String())
	})

	t.Run("read in parts", func(t *testing.T) {
		previousReadCount := outboxReadCount
		outboxReadCount = 2
		t.Cleanup(func() { outboxReadCount = previousReadCount })

		redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
		lessonExistChecker := NewMockLessonExistCheckerInterface(t)
		lessonExistChecker.On("Exists", 2028, uint8(1), uint(234), mock.Anything).Return(true)

		var expectedIds []string
		for i := 0; i < 4; i++ {
			eventHeader := header
			eventHeader.LessonId = uint(150 + i)
			expectedIds = append(expectedIds, addOutboxEntryOf(t, redisClient, events.ScoreEvent{
				ScoreHeader: eventHeader, Parts: []events.ScorePart{part(1, 2)},
			}, `[""]`))
		}

		feedWriter := NewScoresChangesFeedWriter(logging.NewWithoutTime(&bytes.Buffer{}), nil, lessonExistChecker, redisClient)
		assert.NoError(t, feedWriter.restore(context.Background()))

		var restoredIds []string
		for _, event := range feedWriter.readyQueue.queue {
			restoredIds = append(restoredIds, event.outboxId)
		}
		assert.Equal(t, expectedIds, restoredIds)
	})

	t.Run("entries that make no event are dropped", func(t *testing.T) {
		redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
		event := events.ScoreEvent{ScoreHeader: header, Parts: []events.ScorePart{part(1, 2)}}
		payload, _ := json.Marshal(event)

		var badIds []string
		for _, values := range []map[string]any{
			{"event": "{", "stored": `[""]`},
			{"event": string(payload), "stored": "["},
			{"event": string(payload), "stored": `["", ""]`},
			{"event": string(payload), "stored": `["="]`},
		} {
			id, err := redisClient.XAdd(context.Background(), &redis.XAddArgs{Stream: ScoreChangesOutboxKey, Values: values}).Result()
			assert.NoError(t, err)
			badIds = append(badIds, id)
		}

		out := &bytes.Buffer{}
		feedWriter := NewScoresChangesFeedWriter(logging.NewWithoutTime(out), nil, nil, redisClient)
		assert.NoError(t, feedWriter.restore(context.Background()))

		assert.Empty(t, feedWriter.readyQueue.queue)
		assert.Empty(t, feedWriter.waitingQueue.queue)
		assert.Empty(t, outboxIds(t, redisClient))
		output := out.String()
		dropped := `{"level":"WARN","msg":"outbox entry dropped","entry_id":"`
		assert.Contains(t, output, dropped+badIds[0]+`","error":"unexpected end of JSON input","values":{"event":"{","stored":"[\"\"]"}}`+"\n")
		assert.Contains(t, output, dropped+badIds[1]+`","error":"unexpected end of JSON input","values":{`)
		assert.Contains(t, output, dropped+badIds[2]+`","error":"2 stored values for 1 halves","values":{`)
		assert.Contains(t, output, dropped+badIds[3]+`","error":"no half changed","values":{`)
		assert.NotContains(t, output, "restored")
	})

	t.Run("outbox cannot be read", func(t *testing.T) {
		redisServer := miniredis.RunT(t)
		redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
		redisServer.Close()

		err := NewScoresChangesFeedWriter(logging.NewWithoutTime(&bytes.Buffer{}), nil, nil, redisClient).restore(context.Background())

		assert.ErrorContains(t, err, "failed to read the outbox of the scores changes feed: ")
	})
}

// addOutboxEntry adds an entry to the outbox, as ScoreWriter.lua does, and returns its ID.
func addOutboxEntry(t *testing.T, redisClient *redis.Client) string {
	return addOutboxEntryOf(t, redisClient, events.ScoreEvent{}, "[]")
}

func addOutboxEntryOf(t *testing.T, redisClient *redis.Client, event events.ScoreEvent, stored string) string {
	payload, _ := json.Marshal(event)
	id, err := redisClient.XAdd(context.Background(), &redis.XAddArgs{
		Stream: ScoreChangesOutboxKey,
		Values: map[string]any{"event": string(payload), "stored": stored},
	}).Result()
	assert.NoError(t, err)
	return id
}

// outboxIds are the IDs of the entries of the outbox, oldest first.
func outboxIds(t *testing.T, redisClient *redis.Client) []string {
	entries, err := redisClient.XRange(context.Background(), ScoreChangesOutboxKey, "-", "+").Result()
	assert.NoError(t, err)
	ids := []string{}
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	return ids
}

// lockedQueueLen reads the queue length under its lock, for use while ScoresChangesFeedWriter.execute is running.
func lockedQueueLen(queue *eventQueueMutex) int {
	queue.mutex.Lock()
	defer queue.mutex.Unlock()

	return len(queue.queue)
}
