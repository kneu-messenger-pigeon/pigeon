package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	eventsMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/supervisor"
	"github.com/kneu-messenger-pigeon/pigeon/services/realtime-importer/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"io"
	"sync"
	"testing"
	"time"
)

// eventLoopMocks are the loops of an EventLoop, mocked.
type eventLoopMocks struct {
	editedLessonsImporter  *mocks.EditedLessonsImporterInterface
	createdLessonsImporter *mocks.CreatedLessonsImporterInterface
	updatedScoresImporter  *mocks.UpdatedScoresImporterInterface
	deletedScoresImporter  *mocks.DeletedScoresImporterInterface
	deleter                *mocks.EventDeleterInterface
	fetcher                *mocks.EventFetcherInterface
	currentYearWatcher     *mocks.CurrentYearWatcherInterface

	lessonCreateEventConfirmed  chan dekanatevents.LessonCreateEvent
	lessonEditEventConfirmed    chan dekanatevents.LessonEditEvent
	lessonDeletedEventConfirmed chan dekanatevents.LessonDeletedEvent
	scoreEditEventConfirmed     chan dekanatevents.ScoreEditEvent
}

func newEventLoopMocks(t *testing.T) *eventLoopMocks {
	loops := &eventLoopMocks{
		editedLessonsImporter:  mocks.NewEditedLessonsImporterInterface(t),
		createdLessonsImporter: mocks.NewCreatedLessonsImporterInterface(t),
		updatedScoresImporter:  mocks.NewUpdatedScoresImporterInterface(t),
		deletedScoresImporter:  mocks.NewDeletedScoresImporterInterface(t),
		deleter:                mocks.NewEventDeleterInterface(t),
		fetcher:                mocks.NewEventFetcherInterface(t),
		currentYearWatcher:     mocks.NewCurrentYearWatcherInterface(t),

		lessonCreateEventConfirmed:  make(chan dekanatevents.LessonCreateEvent),
		lessonEditEventConfirmed:    make(chan dekanatevents.LessonEditEvent),
		lessonDeletedEventConfirmed: make(chan dekanatevents.LessonDeletedEvent),
		scoreEditEventConfirmed:     make(chan dekanatevents.ScoreEditEvent),
	}

	loops.createdLessonsImporter.On("GetConfirmed").Return(func() <-chan dekanatevents.LessonCreateEvent {
		return loops.lessonCreateEventConfirmed
	}).Maybe()
	loops.editedLessonsImporter.On("GetConfirmed").Return(func() <-chan dekanatevents.LessonEditEvent {
		return loops.lessonEditEventConfirmed
	}).Maybe()
	loops.deletedScoresImporter.On("GetConfirmed").Return(func() <-chan dekanatevents.LessonDeletedEvent {
		return loops.lessonDeletedEventConfirmed
	}).Maybe()
	loops.updatedScoresImporter.On("GetConfirmed").Return(func() <-chan dekanatevents.ScoreEditEvent {
		return loops.scoreEditEventConfirmed
	}).Maybe()

	// the fetch loop fetches until ctx is done
	loops.fetcher.On("Fetch", mock.Anything).Return(func(ctx context.Context) interface{} {
		<-ctx.Done()
		return nil
	}).Maybe()

	return loops
}

func (loops *eventLoopMocks) eventLoop(out io.Writer) *EventLoop {
	return &EventLoop{
		log:                    logging.NewWithoutTime(out),
		fetcher:                loops.fetcher,
		deleter:                loops.deleter,
		editedLessonsImporter:  loops.editedLessonsImporter,
		createdLessonsImporter: loops.createdLessonsImporter,
		updatedScoresImporter:  loops.updatedScoresImporter,
		deletedScoresImporter:  loops.deletedScoresImporter,
		currentYearWatcher:     loops.currentYearWatcher,
	}
}

// runUntilDone returns a mock Run function that reports the start to started, then waits until ctx is done
// and calls then, if not nil.
func runUntilDone(started chan<- string, name string, then func()) func(mock.Arguments) {
	return func(args mock.Arguments) {
		started <- name
		<-args.Get(0).(context.Context).Done()
		if then != nil {
			then()
		}
	}
}

func TestEventLoopExecute(t *testing.T) {
	t.Run("stops when the context is done, after the confirmations of the last polls", func(t *testing.T) {
		loops := newEventLoopMocks(t)
		matchContext := mock.MatchedBy(func(ctx context.Context) bool { return true })

		// the importers confirm the events of their poll in progress after ctx is done
		lessonCreateEvent := dekanatevents.LessonCreateEvent{TypeId: "1"}
		lessonEditEvent := dekanatevents.LessonEditEvent{IsDeleted: true}
		lessonDeletedEvent := dekanatevents.LessonDeletedEvent{CommonEventData: dekanatevents.CommonEventData{LessonId: "2"}}
		scoreEditEvent := dekanatevents.ScoreEditEvent{CommonEventData: dekanatevents.CommonEventData{LessonId: "3"}}

		started := make(chan string, 6)
		loops.createdLessonsImporter.On("Execute", matchContext).Run(runUntilDone(started, "created", func() {
			loops.lessonCreateEventConfirmed <- lessonCreateEvent
		})).Once().Return()
		loops.editedLessonsImporter.On("Execute", matchContext).Run(runUntilDone(started, "edited", func() {
			loops.lessonEditEventConfirmed <- lessonEditEvent
		})).Once().Return()
		loops.deletedScoresImporter.On("Execute", matchContext).Run(runUntilDone(started, "deleted", func() {
			loops.lessonDeletedEventConfirmed <- lessonDeletedEvent
		})).Once().Return()
		loops.updatedScoresImporter.On("Execute", matchContext).Run(runUntilDone(started, "updated", func() {
			loops.scoreEditEventConfirmed <- scoreEditEvent
		})).Once().Return()
		loops.currentYearWatcher.On("Execute", matchContext).Run(runUntilDone(started, "year", nil)).Once().Return()

		// the deleter deletes every confirmed event before it is stopped
		var deletedMutex sync.Mutex
		var deleted []interface{}
		loops.deleter.On("Delete", mock.Anything).Run(func(args mock.Arguments) {
			deletedMutex.Lock()
			defer deletedMutex.Unlock()
			deleted = append(deleted, args.Get(0))
		}).Times(4).Return()
		deletedWhenStopped := make(chan int, 1)
		loops.deleter.On("Execute", matchContext).Run(runUntilDone(started, "deleter", func() {
			deletedMutex.Lock()
			defer deletedMutex.Unlock()
			deletedWhenStopped <- len(deleted)
		})).Once().Return()

		var out syncBuffer
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		executed := make(chan error, 1)
		go func() {
			executed <- loops.eventLoop(&out).execute(ctx)
		}()

		for i := 0; i < 6; i++ {
			select {
			case <-started:
			case <-time.After(testWaitTimeout):
				t.Fatal("the loops have not started in time")
			}
		}
		cancel()

		select {
		case err := <-executed:
			assert.NoError(t, err)
		case <-time.After(testWaitTimeout):
			t.Fatal("execute has not returned after the context was cancelled")
		}

		assert.Equal(t, 4, <-deletedWhenStopped, "the deleter was stopped before it deleted all the confirmed events")
		assert.ElementsMatch(t, []interface{}{lessonCreateEvent, lessonEditEvent, lessonDeletedEvent, scoreEditEvent}, deleted)
		assert.Empty(t, out.String())
	})

	t.Run("a loop that stops stops the others", func(t *testing.T) {
		loops := newEventLoopMocks(t)
		matchContext := mock.MatchedBy(func(ctx context.Context) bool { return true })

		// the edited lessons importer returns at once, the others when they are stopped
		started := make(chan string, 6)
		loops.editedLessonsImporter.On("Execute", matchContext).Once().Return()
		loops.createdLessonsImporter.On("Execute", matchContext).Run(runUntilDone(started, "created", nil)).Once().Return()
		loops.deletedScoresImporter.On("Execute", matchContext).Run(runUntilDone(started, "deleted", nil)).Once().Return()
		loops.updatedScoresImporter.On("Execute", matchContext).Run(runUntilDone(started, "updated", nil)).Once().Return()
		loops.currentYearWatcher.On("Execute", matchContext).Run(runUntilDone(started, "year", nil)).Once().Return()
		loops.deleter.On("Execute", matchContext).Run(runUntilDone(started, "deleter", nil)).Once().Return()

		var out syncBuffer
		executed := make(chan error, 1)
		go func() {
			executed <- loops.eventLoop(&out).execute(context.Background())
		}()

		select {
		case err := <-executed:
			assert.ErrorIs(t, err, supervisor.ErrStopped)
			assert.EqualError(t, err, "edited lessons importer: stopped unexpectedly")
		case <-time.After(testWaitTimeout):
			t.Fatal("execute has not returned after a loop stopped")
		}
		assert.Len(t, started, 5)
	})
}

func TestEventLoopClose(t *testing.T) {
	reader := eventsMocks.NewReaderInterface(t)
	writer := eventsMocks.NewWriterInterface(t)
	var closed []string
	reader.On("Close").Run(func(mock.Arguments) { closed = append(closed, "reader") }).Once().Return(nil)
	writer.On("Close").Run(func(mock.Arguments) { closed = append(closed, "writer") }).Once().Return(errors.New("closed already"))

	(&EventLoop{kafkaClients: []io.Closer{reader, writer}}).close()

	assert.Equal(t, []string{"reader", "writer"}, closed)
}

func TestEventDispatchIncomingEvent(t *testing.T) {
	t.Run("EventLoop dispatchIncomingEvent", func(t *testing.T) {
		out := &bytes.Buffer{}

		// the last Fetch cancels the context
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		editedLessonsImporter := mocks.NewEditedLessonsImporterInterface(t)
		createdLessonsImporter := mocks.NewCreatedLessonsImporterInterface(t)
		updatedScoresImporter := mocks.NewUpdatedScoresImporterInterface(t)
		deletedScoresImporter := mocks.NewDeletedScoresImporterInterface(t)

		deleter := mocks.NewEventDeleterInterface(t)
		fetcher := mocks.NewEventFetcherInterface(t)

		scoreEditEvent := dekanatevents.ScoreEditEvent{}
		lessonCreateEvent := dekanatevents.LessonCreateEvent{}
		lessonEditEvent := dekanatevents.LessonEditEvent{}
		lessonDeletedEvent := dekanatevents.LessonDeletedEvent{}

		updatedScoresImporter.On("AddEvent", scoreEditEvent).Once().Return()
		createdLessonsImporter.On("AddEvent", lessonCreateEvent).Once().Return()
		deletedScoresImporter.On("AddEvent", lessonDeletedEvent).Once().Return()
		editedLessonsImporter.On("AddEvent", lessonEditEvent).Once().Return()
		// extra call based on dekanatEvents.LessonDeletedEvent
		editedLessonsImporter.On("AddEvent", dekanatevents.LessonEditEvent{
			CommonEventData: lessonDeletedEvent.CommonEventData,
			IsDeleted:       true,
		}).Once().Return()

		fetcher.On("Fetch", ctx).Return(scoreEditEvent).Once()
		fetcher.On("Fetch", ctx).Return(lessonCreateEvent).Once()
		fetcher.On("Fetch", ctx).Return(lessonEditEvent).Once()
		fetcher.On("Fetch", ctx).Return(lessonDeletedEvent).Once()
		fetcher.On("Fetch", ctx).Return(func(ctx context.Context) interface{} {
			cancel()
			return nil
		})

		eventLoop := EventLoop{
			log:                    logging.NewWithoutTime(out),
			fetcher:                fetcher,
			deleter:                deleter,
			editedLessonsImporter:  editedLessonsImporter,
			createdLessonsImporter: createdLessonsImporter,
			updatedScoresImporter:  updatedScoresImporter,
			deletedScoresImporter:  deletedScoresImporter,
		}

		eventLoop.dispatchIncomingEvent(ctx)

		editedLessonsImporter.AssertExpectations(t)
		createdLessonsImporter.AssertExpectations(t)
		updatedScoresImporter.AssertExpectations(t)
		deletedScoresImporter.AssertExpectations(t)

		deleter.AssertExpectations(t)
		fetcher.AssertExpectations(t)
	})
}

func TestEventLoopDispatchConfirmedEvent(t *testing.T) {
	t.Run("EventLoop dispatchConfirmedEvent", func(t *testing.T) {
		out := &bytes.Buffer{}

		editedLessonsImporter := mocks.NewEditedLessonsImporterInterface(t)
		createdLessonsImporter := mocks.NewCreatedLessonsImporterInterface(t)
		updatedScoresImporter := mocks.NewUpdatedScoresImporterInterface(t)
		deletedScoresImporter := mocks.NewDeletedScoresImporterInterface(t)

		deleter := mocks.NewEventDeleterInterface(t)
		fetcher := mocks.NewEventFetcherInterface(t)

		scoreEditEvent := dekanatevents.ScoreEditEvent{}
		lessonCreateEvent := dekanatevents.LessonCreateEvent{}
		lessonEditEvent := dekanatevents.LessonEditEvent{}
		lessonDeletedEvent := dekanatevents.LessonDeletedEvent{}

		lessonCreateEventConfirmed := make(chan dekanatevents.LessonCreateEvent)
		lessonEditEventConfirmed := make(chan dekanatevents.LessonEditEvent)
		lessonDeletedEventConfirmed := make(chan dekanatevents.LessonDeletedEvent)
		scoreEditEventConfirmed := make(chan dekanatevents.ScoreEditEvent)

		editedLessonsImporter.On("GetConfirmed").Return(func() <-chan dekanatevents.LessonEditEvent {
			return lessonEditEventConfirmed
		})
		createdLessonsImporter.On("GetConfirmed").Return(func() <-chan dekanatevents.LessonCreateEvent {
			return lessonCreateEventConfirmed
		})
		updatedScoresImporter.On("GetConfirmed").Return(func() <-chan dekanatevents.ScoreEditEvent {
			return scoreEditEventConfirmed
		})
		deletedScoresImporter.On("GetConfirmed").Return(func() <-chan dekanatevents.LessonDeletedEvent {
			return lessonDeletedEventConfirmed
		})

		deleter.On("Delete", lessonEditEvent).Once().Return()
		deleter.On("Delete", lessonCreateEvent).Once().Return()
		deleter.On("Delete", scoreEditEvent).Once().Return()
		deleter.On("Delete", lessonDeletedEvent).Once().Return()

		eventLoop := EventLoop{
			log:                    logging.NewWithoutTime(out),
			fetcher:                fetcher,
			deleter:                deleter,
			editedLessonsImporter:  editedLessonsImporter,
			createdLessonsImporter: createdLessonsImporter,
			updatedScoresImporter:  updatedScoresImporter,
			deletedScoresImporter:  deletedScoresImporter,
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		go func() {
			lessonCreateEventConfirmed <- lessonCreateEvent
			lessonEditEventConfirmed <- lessonEditEvent
			lessonDeletedEventConfirmed <- lessonDeletedEvent
			scoreEditEventConfirmed <- scoreEditEvent

			// all events are received: dispatchConfirmedEvent deletes the last one before it checks the context again
			cancel()
		}()

		timeout := time.After(testWaitTimeout)
		done := make(chan bool)
		go func() {
			// testing with timeout
			eventLoop.dispatchConfirmedEvent(ctx)
			done <- true
		}()

		select {
		case <-timeout:
			cancel()
			t.Fatal("Test didn't finish in time")
		case <-done:
		}

		editedLessonsImporter.AssertExpectations(t)
		createdLessonsImporter.AssertExpectations(t)
		updatedScoresImporter.AssertExpectations(t)
		deletedScoresImporter.AssertExpectations(t)

		deleter.AssertExpectations(t)
		fetcher.AssertExpectations(t)
	})
}
