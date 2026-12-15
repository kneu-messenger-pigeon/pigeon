package clientframework

import (
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreclient"
	"log/slog"
	"sync"
)

type ScoreChangedEventHandler struct {
	log                          *slog.Logger
	serviceContainer             *ServiceContainer
	debugLogger                  *DebugLogger
	repository                   UserRepositoryInterface
	scoreClient                  scoreclient.ClientInterface
	scoreChangedEventComposer    ScoreChangeEventComposerInterface
	scoreChangedStateStorage     ScoreChangedStateStorageInterface
	scoreChangedMessageIdStorage ScoreChangedMessageIdStorageInterface
	multiMutex                   MultiMutex
	// sending counts the events whose messages are being sent
	sending sync.WaitGroup
}

type ScoreChangedEventPayload struct {
	scoreapi.DisciplineScore
	Previous scoreapi.Score
}

func (handler *ScoreChangedEventHandler) GetExpectedMessageKey() string {
	return events.ScoreChangedEventName
}

func (handler *ScoreChangedEventHandler) GetExpectedEventType() any {
	return &events.ScoreChangedEvent{}
}

// Commit waits until the messages of the handled events are sent: the consumer commits the events after it,
// so an event whose messages a stop cut off is handled again after the restart.
func (handler *ScoreChangedEventHandler) Commit() error {
	handler.sending.Wait()
	return nil
}

// Handle gets the score that the event changed from score-storage, then sends the messages of the change in
// a goroutine of its own. An error of score-storage is returned, for the consumer to handle the event again:
// one of a restart of score-storage is transient. Its answer to a wrong request, such as the 404 of a lesson
// that it does not hold any more, is permanent.
//
// The events of one score, a lesson of a student, are handled one at a time: the score is got under the lock of
// the score, which the goroutine keeps until the messages are sent. So the event after gets the score after,
// and finds the state of the change sent if the score did not change since.
func (handler *ScoreChangedEventHandler) Handle(s any) error {
	event := s.(*events.ScoreChangedEvent)

	if handler.serviceContainer == nil || handler.serviceContainer.ClientController == nil {
		return nil
	}

	chatIds := handler.repository.GetClientUserIds(event.StudentId)

	handler.debugLogger.Debug(
		"score change received", "lesson_id", event.LessonId, "student_id", event.StudentId, "chat_ids", chatIds,
	)
	if len(chatIds) == 0 {
		return nil
	}

	// a handled event may come again, after a retry or a restart: the first previous score saved stays
	handler.scoreChangedEventComposer.SavePreviousScore(event)

	// each score could be identified by lessonId and studentId
	mutex := handler.multiMutex.Get((event.LessonId & event.StudentId) * (event.LessonId | event.StudentId))
	mutex.Lock()
	handler.debugLogger.Debug("score lock taken", "lesson_id", event.LessonId, "student_id", event.StudentId)

	disciplineScore, err := handler.scoreClient.GetStudentScore(
		uint32(event.StudentId), int(event.DisciplineId), int(event.LessonId),
	)
	if err != nil {
		// not held while the consumer waits to retry: the events of the other scores go on
		mutex.Unlock()
		scoreApiGetScoreAfterChangeErrorCount.Inc()
		err = fmt.Errorf("GetStudentScore of lesson %d, student %d: %w", event.LessonId, event.StudentId, err)
		if scoreclient.IsClientError(err) {
			return kafkaconsumer.Permanent(err)
		}
		return err
	}

	// The event carries every changed half of the lesson, so the controller is called at once:
	// there is no second half of the same change to wait for.
	handler.sending.Add(1)
	go func() {
		defer handler.sending.Done()
		defer mutex.Unlock()
		handler.callControllerAction(event, chatIds, &disciplineScore)
	}()
	return nil
}

// callControllerAction sends the change of the score to the chats, unless they have it already.
func (handler *ScoreChangedEventHandler) callControllerAction(
	event *events.ScoreChangedEvent, chatIds []string, disciplineScore *scoreapi.DisciplineScore,
) {
	previousScore := handler.scoreChangedEventComposer.Compose(event, &disciplineScore.Score)

	// a score of a half is a number, or null when the half has none
	handler.debugLogger.Debug(
		"score change composed", "lesson_id", event.LessonId, "student_id", event.StudentId,
		"first_score", disciplineScore.Score.FirstScore, "second_score", disciplineScore.Score.SecondScore,
		"previous_first_score", previousScore.FirstScore, "previous_second_score", previousScore.SecondScore,
	)

	// a change whose messages were sent has its state stored: an event handled again sends none
	newState := CalculateState(&disciplineScore.Score, previousScore)
	if handler.scoreChangedStateStorage.Get(event.StudentId, event.LessonId) == newState {
		handler.debugLogger.Debug(
			"score change sent already, skipped", "lesson_id", event.LessonId, "student_id", event.StudentId,
		)
		return
	}

	previousMessageIds := handler.scoreChangedMessageIdStorage.GetAll(event.StudentId, event.LessonId)
	for _, chatId := range chatIds {
		scoreChangesSendCount.Inc()
		err, newMessageId := handler.serviceContainer.ClientController.ScoreChangedAction(
			chatId, previousMessageIds[chatId], disciplineScore, previousScore,
		)

		if err != nil {
			// the chat does not get the change
			scoreChangeActionErrorCount.Inc()
			handler.log.Error(
				"score change send failed", "lesson_id", event.LessonId, "student_id", event.StudentId,
				"chat_id", chatId, "error", err,
			)
		} else {
			handler.debugLogger.Debug(
				"score change sent", "lesson_id", event.LessonId, "student_id", event.StudentId,
				"chat_id", chatId, "message_id", newMessageId,
			)
		}

		if newMessageId != previousMessageIds[chatId] && (newMessageId != "" || err == nil) {
			handler.debugLogger.Debug(
				"saving score message id", "lesson_id", event.LessonId, "student_id", event.StudentId,
				"chat_id", chatId, "message_id", newMessageId,
			)
			handler.scoreChangedMessageIdStorage.Set(event.StudentId, event.LessonId, chatId, newMessageId)
		}
	}

	handler.scoreChangedStateStorage.Set(event.StudentId, event.LessonId, newState)
}
