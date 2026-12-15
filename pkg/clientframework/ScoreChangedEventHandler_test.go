package clientframework

import (
	"bytes"
	"context"
	"errors"
	"github.com/alicebob/miniredis/v2"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreclient"
	scoreMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/scoreclient/mocks"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"net/http"
	"runtime"
	"testing"
	"time"
)

func TestScoreChangedEventHandler_GetExpectedMessageKey(t *testing.T) {
	handler := &ScoreChangedEventHandler{}
	assert.Equal(t, events.ScoreChangedEventName, handler.GetExpectedMessageKey())
}

func TestScoreChangedEventHandler_GetExpectedEventType(t *testing.T) {
	handler := &ScoreChangedEventHandler{}
	assert.IsType(t, &events.ScoreChangedEvent{}, handler.GetExpectedEventType())
}

func TestScoreChangedEventHandler_Handle(t *testing.T) {
	t.Run("success_created_scores_no_previous_message", func(t *testing.T) {
		event := events.ScoreChangedEvent{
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

		disciplineScore := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   int(event.DisciplineId),
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2.5),
			},
		}

		chatIds := []string{
			"test-chat-id-1",
			"test-chat-id-2",
		}

		expectedMessageIds := []string{
			"chat-message-id-1",
			"chat-message-id-2",
		}

		previousScore := &scoreapi.Score{}
		clientController := mocks.NewClientControllerInterface(t)

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetClientUserIds", event.StudentId).Return(chatIds)

		scoreClient := scoreMocks.NewClientInterface(t)
		scoreClient.On("GetStudentScore", uint32(event.StudentId), int(event.DisciplineId), int(event.LessonId)).
			Return(disciplineScore, nil)

		scoreChangeEventComposer := mocks.NewScoreChangeEventComposerInterface(t)
		scoreChangeEventComposer.On("SavePreviousScore", &event).Return()
		scoreChangeEventComposer.On("Compose", &event, &disciplineScore.Score).Return(previousScore)

		// state Set is the last call of the handler goroutine: once it is made, the controller was called for every chat
		handlerDone := make(chan struct{})
		stateStorage := mocks.NewScoreChangedStateStorageInterface(t)
		stateStorage.On("Get", event.StudentId, event.LessonId).Once().Return("")
		stateStorage.On("Set", event.StudentId, event.LessonId, mock.Anything).Once().
			Run(func(mock.Arguments) { close(handlerDone) }).Return()

		messageIdStorage := mocks.NewScoreChangedMessageIdStorageInterface(t)
		messageIdStorage.On("GetAll", event.StudentId, event.LessonId).Return(models.ScoreChangedMessageMap{})

		messageIdStorage.On("Set", event.StudentId, event.LessonId, chatIds[0], expectedMessageIds[0]).Return()
		messageIdStorage.On("Set", event.StudentId, event.LessonId, chatIds[1], expectedMessageIds[1]).Return()

		handler := ScoreChangedEventHandler{
			log:                          logging.NewWithoutTime(&bytes.Buffer{}),
			debugLogger:                  &DebugLogger{},
			repository:                   userRepository,
			scoreClient:                  scoreClient,
			scoreChangedEventComposer:    scoreChangeEventComposer,
			scoreChangedStateStorage:     stateStorage,
			scoreChangedMessageIdStorage: messageIdStorage,
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}

		clientController.On("ScoreChangedAction", chatIds[0], "", &disciplineScore, previousScore).
			Once().Return(nil, expectedMessageIds[0])
		clientController.On("ScoreChangedAction", chatIds[1], "", &disciplineScore, previousScore).
			Once().Return(nil, expectedMessageIds[1])

		handleStartedAt := time.Now()
		err := handler.Handle(&event)
		assert.NoError(t, err)
		waitClosed(t, handlerDone)
		// The event carries only the first half. Before the halves were grouped, the handler slept here
		// (1 s by default) in case the second half came in another event.
		assert.Less(t, time.Since(handleStartedAt), time.Second)
	})

	t.Run("success_created_both_halves_in_one_event", func(t *testing.T) {
		event := events.ScoreChangedEvent{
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
							Value: 2.5,
						},
						UpdatedAt: time.Date(2028, time.Month(11), 18, 14, 30, 40, 0, time.Local),
					},
					Previous: events.ScoreValue{
						IsDeleted: true,
					},
				},
				{
					ScorePart: events.ScorePart{
						Id:         112234,
						LessonPart: 2,
						ScoreValue: events.ScoreValue{
							Value: 3,
						},
						UpdatedAt: time.Date(2028, time.Month(11), 18, 14, 30, 40, 0, time.Local),
					},
					Previous: events.ScoreValue{
						IsDeleted: true,
					},
				},
			},
		}

		disciplineScore := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   int(event.DisciplineId),
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore:  floatPointer(2.5),
				SecondScore: floatPointer(3),
			},
		}

		// neither half existed before the event
		expectedPreviousScore := &scoreapi.Score{
			Lesson: disciplineScore.Score.Lesson,
		}

		chatId := "test-chat-id-1"
		expectedMessageId := "chat-message-id-1"

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetClientUserIds", event.StudentId).Return([]string{chatId})

		scoreClient := scoreMocks.NewClientInterface(t)
		scoreClient.On("GetStudentScore", uint32(event.StudentId), int(event.DisciplineId), int(event.LessonId)).
			Once().Return(disciplineScore, nil)

		redisClient := redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    miniredis.RunT(t).Addr(),
		})

		// state Set is the last call of the handler goroutine
		handlerDone := make(chan struct{})
		stateStorage := mocks.NewScoreChangedStateStorageInterface(t)
		stateStorage.On("Get", event.StudentId, event.LessonId).Once().Return("")
		stateStorage.On("Set", event.StudentId, event.LessonId, mock.Anything).Once().
			Run(func(mock.Arguments) { close(handlerDone) }).Return()

		messageIdStorage := mocks.NewScoreChangedMessageIdStorageInterface(t)
		messageIdStorage.On("GetAll", event.StudentId, event.LessonId).Return(models.ScoreChangedMessageMap{})
		messageIdStorage.On("Set", event.StudentId, event.LessonId, chatId, expectedMessageId).Once().Return()

		// one message for both halves
		clientController := mocks.NewClientControllerInterface(t)
		clientController.On("ScoreChangedAction", chatId, "", &disciplineScore, expectedPreviousScore).
			Once().Return(nil, expectedMessageId)

		handler := ScoreChangedEventHandler{
			log:         logging.NewWithoutTime(&bytes.Buffer{}),
			debugLogger: &DebugLogger{},
			repository:  userRepository,
			scoreClient: scoreClient,
			scoreChangedEventComposer: &ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(&bytes.Buffer{}),
				redis:         redisClient,
				storageExpire: time.Minute * 5,
			},
			scoreChangedStateStorage:     stateStorage,
			scoreChangedMessageIdStorage: messageIdStorage,
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}

		err := handler.Handle(&event)
		assert.NoError(t, err)
		waitClosed(t, handlerDone)

		// the previous values of both halves are saved from the one event
		assert.Equal(
			t, map[string]string{"f": IsDeletedScoreValue, "s": IsDeletedScoreValue},
			redisClient.HGetAll(context.Background(), "SC:150:123").Val(),
		)
	})

	t.Run("success_created_scores_has_previous_message", func(t *testing.T) {
		event := events.ScoreChangedEvent{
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
		disciplineScore := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   int(event.DisciplineId),
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2.5),
			},
		}

		chatIds := []string{
			"test-chat-id-1",
			"test-chat-id-2",
		}

		existsMessageIds := []string{
			"chat-message-id-1",
			"chat-message-id-2",
		}

		previousScore := &scoreapi.Score{}

		clientController := mocks.NewClientControllerInterface(t)

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetClientUserIds", event.StudentId).Return(chatIds)

		scoreClient := scoreMocks.NewClientInterface(t)
		scoreClient.On("GetStudentScore", uint32(event.StudentId), int(event.DisciplineId), int(event.LessonId)).Return(disciplineScore, nil)

		scoreChangeEventComposer := mocks.NewScoreChangeEventComposerInterface(t)
		scoreChangeEventComposer.On("SavePreviousScore", &event).Return()
		scoreChangeEventComposer.On("Compose", &event, &disciplineScore.Score).Return(previousScore)

		stateStorage := mocks.NewScoreChangedStateStorageInterface(t)
		stateStorage.On("Get", event.StudentId, event.LessonId).Once().Return("123")
		stateStorage.On("Set", event.StudentId, event.LessonId, mock.Anything).Once().Return()

		messageIdStorage := mocks.NewScoreChangedMessageIdStorageInterface(t)
		messageIdStorage.On("GetAll", event.StudentId, event.LessonId).
			Return(models.ScoreChangedMessageMap{
				chatIds[0]: existsMessageIds[0],
				chatIds[1]: existsMessageIds[1],
			})

		handler := ScoreChangedEventHandler{
			log:                          logging.NewWithoutTime(&bytes.Buffer{}),
			debugLogger:                  &DebugLogger{},
			repository:                   userRepository,
			scoreClient:                  scoreClient,
			scoreChangedEventComposer:    scoreChangeEventComposer,
			scoreChangedStateStorage:     stateStorage,
			scoreChangedMessageIdStorage: messageIdStorage,
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}

		clientController.On("ScoreChangedAction", chatIds[0], existsMessageIds[0], &disciplineScore, previousScore).
			Return(nil, existsMessageIds[0])
		clientController.On("ScoreChangedAction", chatIds[1], existsMessageIds[1], &disciplineScore, previousScore).
			Return(nil, existsMessageIds[1])

		err := handler.Handle(&event)
		// wait for async coroutine call
		time.Sleep(time.Millisecond * 40)
		assert.NoError(t, err)

		// no changes - no need to save in storage
		messageIdStorage.AssertNumberOfCalls(t, "Set", 0)
	})

	t.Run("success_created_scores_remove_previous_message", func(t *testing.T) {
		event := events.ScoreChangedEvent{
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
		disciplineScore := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   int(event.DisciplineId),
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2.5),
			},
		}

		chatIds := []string{
			"test-chat-id-1",
			"test-chat-id-2",
		}

		previousMessageIds := []string{
			"chat-message-id-1",
			"chat-message-id-2",
		}

		previousScore := &scoreapi.Score{}

		clientController := mocks.NewClientControllerInterface(t)

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetClientUserIds", event.StudentId).Return(chatIds)

		scoreClient := scoreMocks.NewClientInterface(t)
		scoreClient.On("GetStudentScore", uint32(event.StudentId), int(event.DisciplineId), int(event.LessonId)).Return(disciplineScore, nil)

		scoreChangeEventComposer := mocks.NewScoreChangeEventComposerInterface(t)
		scoreChangeEventComposer.On("SavePreviousScore", &event).Return()
		scoreChangeEventComposer.On("Compose", &event, &disciplineScore.Score).Return(previousScore)

		stateStorage := mocks.NewScoreChangedStateStorageInterface(t)
		stateStorage.On("Get", event.StudentId, event.LessonId).Once().Return("123")
		stateStorage.On("Set", event.StudentId, event.LessonId, mock.Anything).Once().Return()

		messageIdStorage := mocks.NewScoreChangedMessageIdStorageInterface(t)
		messageIdStorage.On("GetAll", event.StudentId, event.LessonId).
			Return(models.ScoreChangedMessageMap{
				chatIds[0]: previousMessageIds[0],
				chatIds[1]: previousMessageIds[1],
			})

		messageIdStorage.On("Set", event.StudentId, event.LessonId, chatIds[0], "").Return()
		messageIdStorage.On("Set", event.StudentId, event.LessonId, chatIds[1], "").Return()

		handler := ScoreChangedEventHandler{
			log:                          logging.NewWithoutTime(&bytes.Buffer{}),
			debugLogger:                  &DebugLogger{},
			repository:                   userRepository,
			scoreClient:                  scoreClient,
			scoreChangedEventComposer:    scoreChangeEventComposer,
			scoreChangedStateStorage:     stateStorage,
			scoreChangedMessageIdStorage: messageIdStorage,
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}

		clientController.On("ScoreChangedAction", chatIds[0], previousMessageIds[0], &disciplineScore, previousScore).
			Return(nil, "")
		clientController.On("ScoreChangedAction", chatIds[1], previousMessageIds[1], &disciplineScore, previousScore).
			Return(nil, "")

		err := handler.Handle(&event)
		// wait for async coroutine call
		time.Sleep(time.Millisecond * 40)
		assert.NoError(t, err)
	})

	t.Run("success_created_scores_controller_action_err", func(t *testing.T) {
		expectedError := errors.New("test expected error")

		out := &bytes.Buffer{}

		event := events.ScoreChangedEvent{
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

		disciplineScore := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   int(event.DisciplineId),
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2.5),
			},
		}

		chatIds := []string{
			"test-chat-id-1",
			"test-chat-id-2",
			"test-chat-id-3",
		}

		expectedMessageIds := []string{
			"chat-message-id-1",
			"chat-message-id-2",
			"chat-message-id-3",
		}

		previousScore := &scoreapi.Score{}
		clientController := mocks.NewClientControllerInterface(t)

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetClientUserIds", event.StudentId).Return(chatIds)

		scoreClient := scoreMocks.NewClientInterface(t)
		scoreClient.On(
			"GetStudentScore", uint32(event.StudentId), int(event.DisciplineId), int(event.LessonId),
		).Return(disciplineScore, nil)

		scoreChangeEventComposer := mocks.NewScoreChangeEventComposerInterface(t)
		scoreChangeEventComposer.On("SavePreviousScore", &event).Return()
		scoreChangeEventComposer.On("Compose", &event, &disciplineScore.Score).Return(previousScore)

		// state Set is the last call of the handler goroutine: once it is made, all errors are written to out
		handlerDone := make(chan struct{})
		stateStorage := mocks.NewScoreChangedStateStorageInterface(t)
		stateStorage.On("Get", event.StudentId, event.LessonId).Once().Return("123")
		stateStorage.On("Set", event.StudentId, event.LessonId, mock.Anything).Once().
			Run(func(mock.Arguments) { close(handlerDone) }).Return()

		messageIdStorage := mocks.NewScoreChangedMessageIdStorageInterface(t)
		messageIdStorage.On("GetAll", event.StudentId, event.LessonId).Return(models.ScoreChangedMessageMap{})
		messageIdStorage.On("Set", event.StudentId, event.LessonId, chatIds[0], expectedMessageIds[0]).Return()
		messageIdStorage.On("Set", event.StudentId, event.LessonId, chatIds[1], expectedMessageIds[1]).Return()

		clientController.On("ScoreChangedAction", chatIds[0], "", &disciplineScore, previousScore).
			Return(expectedError, expectedMessageIds[0])
		clientController.On("ScoreChangedAction", chatIds[1], "", &disciplineScore, previousScore).
			Return(nil, expectedMessageIds[1])

		clientController.On("ScoreChangedAction", chatIds[2], "", &disciplineScore, previousScore).
			Return(expectedError, "")

		log := logging.NewWithoutTime(out)
		handler := ScoreChangedEventHandler{
			log:                          log,
			debugLogger:                  &DebugLogger{log: log, enabled: true},
			repository:                   userRepository,
			scoreClient:                  scoreClient,
			scoreChangedEventComposer:    scoreChangeEventComposer,
			scoreChangedStateStorage:     stateStorage,
			scoreChangedMessageIdStorage: messageIdStorage,
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}

		err := handler.Handle(&event)
		assert.NoError(t, err)
		// wait for async coroutine call
		waitClosed(t, handlerDone)

		// the DEBUG records of the debug logger, around the failed sends
		ids := `"lesson_id":150,"student_id":123`
		failed := func(chatId string) string {
			return `{"level":"ERROR","msg":"score change send failed",` + ids + `,"chat_id":"` + chatId + `",` +
				`"error":"test expected error"}` + "\n"
		}
		assert.Equal(
			t,
			`{"level":"DEBUG","msg":"score change received",`+ids+`,"chat_ids":["test-chat-id-1","test-chat-id-2","test-chat-id-3"]}`+"\n"+
				`{"level":"DEBUG","msg":"score lock taken",`+ids+`}`+"\n"+
				`{"level":"DEBUG","msg":"score change composed",`+ids+`,"first_score":2.5,"second_score":null,`+
				`"previous_first_score":null,"previous_second_score":null}`+"\n"+
				failed("test-chat-id-1")+
				`{"level":"DEBUG","msg":"saving score message id",`+ids+`,"chat_id":"test-chat-id-1","message_id":"chat-message-id-1"}`+"\n"+
				`{"level":"DEBUG","msg":"score change sent",`+ids+`,"chat_id":"test-chat-id-2","message_id":"chat-message-id-2"}`+"\n"+
				`{"level":"DEBUG","msg":"saving score message id",`+ids+`,"chat_id":"test-chat-id-2","message_id":"chat-message-id-2"}`+"\n"+
				failed("test-chat-id-3"),
			out.String(),
		)
		messageIdStorage.AssertNotCalled(t, "Set", event.StudentId, event.LessonId, chatIds[2], expectedMessageIds[2])
	})

	t.Run("score_client_err", func(t *testing.T) {
		event := &events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{
				StudentId:    456,
				LessonId:     150,
				DisciplineId: 234,
			},
			Parts: []events.ScorePartChange{
				{
					ScorePart: events.ScorePart{
						Id:         112233,
						LessonPart: 1,
					},
				},
			},
		}

		testCases := map[string]struct {
			err         error
			isPermanent bool
		}{
			// score-storage restarts: the consumer handles the event again
			"transient": {err: &scoreclient.StatusError{StatusCode: http.StatusBadGateway}},
			// score-storage does not hold the lesson any more: the consumer skips the event
			"permanent": {
				err:         &scoreclient.StatusError{StatusCode: http.StatusNotFound, Message: "Lesson not exists: 150"},
				isPermanent: true,
			},
		}
		for name, testCase := range testCases {
			t.Run(name, func(t *testing.T) {
				clientController := mocks.NewClientControllerInterface(t)

				userRepository := mocks.NewUserRepositoryInterface(t)
				userRepository.On("GetClientUserIds", event.StudentId).Return([]string{"test-chat-id-1"})

				scoreClient := scoreMocks.NewClientInterface(t)
				scoreClient.On(
					"GetStudentScore", uint32(event.StudentId), int(event.DisciplineId), int(event.LessonId),
				).Return(scoreapi.DisciplineScore{}, testCase.err)

				scoreChangeEventComposer := mocks.NewScoreChangeEventComposerInterface(t)
				scoreChangeEventComposer.On("SavePreviousScore", event).Return()

				handler := ScoreChangedEventHandler{
					log:                       logging.NewWithoutTime(&bytes.Buffer{}),
					debugLogger:               &DebugLogger{},
					repository:                userRepository,
					scoreClient:               scoreClient,
					scoreChangedEventComposer: scoreChangeEventComposer,
					serviceContainer: &ServiceContainer{
						ClientController: clientController,
					},
				}
				errorCount := scoreApiGetScoreAfterChangeErrorCount.Get()

				err := handler.Handle(event)

				assert.ErrorIs(t, err, testCase.err)
				assert.Equal(t, testCase.isPermanent, errors.Is(err, kafkaconsumer.ErrPermanent))
				assert.ErrorContains(t, err, "GetStudentScore of lesson 150, student 456: ")
				assert.Equal(t, errorCount+1, scoreApiGetScoreAfterChangeErrorCount.Get())
				// the lock of the score is not held while the consumer waits to retry, and no message is being sent
				mutex := handler.multiMutex.Get((event.LessonId & event.StudentId) * (event.LessonId | event.StudentId))
				assert.True(t, mutex.TryLock())
				mutex.Unlock()
				assert.NoError(t, handler.Commit())
			})
		}
	})
	t.Run("success_no_chat_ids", func(t *testing.T) {
		event := &events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{
				StudentId: 456,
			},
		}

		clientController := mocks.NewClientControllerInterface(t)

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetClientUserIds", event.StudentId).Return([]string{})

		handler := ScoreChangedEventHandler{
			log:         logging.NewWithoutTime(&bytes.Buffer{}),
			debugLogger: &DebugLogger{},
			repository:  userRepository,
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}
		err := handler.Handle(event)
		assert.NoError(t, err)
	})

	t.Run("success_no_service_container", func(t *testing.T) {
		handler := ScoreChangedEventHandler{
			log:              logging.NewWithoutTime(&bytes.Buffer{}),
			debugLogger:      &DebugLogger{},
			serviceContainer: &ServiceContainer{},
		}
		err := handler.Handle(&events.ScoreChangedEvent{})
		assert.NoError(t, err)
	})

	t.Run("same_change_state_no_send_message", func(t *testing.T) {
		event := events.ScoreChangedEvent{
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

		disciplineScore := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   int(event.DisciplineId),
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2.5),
			},
		}

		previousScore := &scoreapi.Score{
			Lesson: disciplineScore.Score.Lesson,
		}

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetClientUserIds", event.StudentId).Return([]string{"test-chat-id-1"})

		scoreClient := scoreMocks.NewClientInterface(t)
		scoreClient.
			On("GetStudentScore", uint32(event.StudentId), int(event.DisciplineId), int(event.LessonId)).
			Once().
			Return(disciplineScore, nil)

		scoreChangeEventComposer := mocks.NewScoreChangeEventComposerInterface(t)
		scoreChangeEventComposer.On("SavePreviousScore", &event).Return()
		scoreChangeEventComposer.On("Compose", &event, &disciplineScore.Score).Return(previousScore)

		previousState := CalculateState(&disciplineScore.Score, previousScore)

		stateStorage := mocks.NewScoreChangedStateStorageInterface(t)
		stateStorage.On("Get", event.StudentId, event.LessonId).Once().Return(previousState)

		clientController := mocks.NewClientControllerInterface(t)

		handler := ScoreChangedEventHandler{
			log:                          logging.NewWithoutTime(&bytes.Buffer{}),
			debugLogger:                  &DebugLogger{},
			repository:                   userRepository,
			scoreClient:                  scoreClient,
			scoreChangedEventComposer:    scoreChangeEventComposer,
			scoreChangedStateStorage:     stateStorage,
			scoreChangedMessageIdStorage: mocks.NewScoreChangedMessageIdStorageInterface(t),
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}

		err := handler.Handle(&event)
		assert.NoError(t, err)
		runtime.Gosched()
		time.Sleep(time.Millisecond * 40)
		clientController.AssertNumberOfCalls(t, "ScoreChangedAction", 0)
	})

	t.Run("success_created_scores_race_condition", func(t *testing.T) {
		event1 := events.ScoreChangedEvent{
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

		event2 := events.ScoreChangedEvent{
			ScoreHeader: events.ScoreHeader{
				StudentId:    event1.StudentId,
				LessonId:     event1.LessonId,
				DisciplineId: event1.DisciplineId,
				Year:         event1.Year,
				Semester:     event1.Semester,
				SyncedAt:     time.Date(2028, time.Month(11), 18, 14, 35, 13, 0, time.Local),
			},
			Parts: []events.ScorePartChange{
				{
					ScorePart: events.ScorePart{
						Id:         event1.Parts[0].Id,
						LessonPart: 2,
						ScoreValue: events.ScoreValue{
							Value:     3,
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

		disciplineScore1 := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   int(event1.DisciplineId),
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event1.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(2.5),
			},
		}

		disciplineScore2 := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   int(event1.DisciplineId),
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   int(event1.LessonId),
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				SecondScore: floatPointer(3),
			},
		}

		chatIds := []string{
			"test-chat-id-1",
			"test-chat-id-2",
		}

		createdMessageIds := []string{
			"chat-message-id-1",
			"chat-message-id-2",
		}

		previousScore := scoreapi.Score{
			Lesson: disciplineScore1.Score.Lesson,
		}

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetClientUserIds", event1.StudentId).Return(chatIds)

		scoreClient := scoreMocks.NewClientInterface(t)
		scoreClient.
			On("GetStudentScore", uint32(event1.StudentId), int(event1.DisciplineId), int(event1.LessonId)).
			Once().
			Return(disciplineScore1, nil)

		redisClient := redis.NewClient(&redis.Options{
			Network: "tcp",
			Addr:    miniredis.RunT(t).Addr(),
		})

		firstMessageSendingWait := make(chan time.Time)

		clientController := mocks.NewClientControllerInterface(t)
		clientController.On("ScoreChangedAction", chatIds[0], "", &disciplineScore1, &previousScore).
			Once().WaitUntil(firstMessageSendingWait).
			Return(nil, createdMessageIds[0])

		clientController.On("ScoreChangedAction", chatIds[1], "", &disciplineScore1, &previousScore).
			Once().WaitUntil(firstMessageSendingWait).
			Return(nil, createdMessageIds[1])

		handler := ScoreChangedEventHandler{
			log:         logging.NewWithoutTime(&bytes.Buffer{}),
			debugLogger: &DebugLogger{},
			repository:  userRepository,
			scoreClient: scoreClient,
			scoreChangedEventComposer: &ScoreChangeEventComposer{
				log:           logging.NewWithoutTime(&bytes.Buffer{}),
				redis:         redisClient,
				storageExpire: time.Minute * 5,
			},
			scoreChangedStateStorage: &ScoreChangedStateStorage{
				redis:         redisClient,
				storageExpire: time.Minute,
			},
			scoreChangedMessageIdStorage: &ScoreChangedMessageIdStorage{
				log:           logging.NewWithoutTime(&bytes.Buffer{}),
				redis:         redisClient,
				storageExpire: time.Minute,
			},
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}

		err := handler.Handle(&event1)
		assert.NoError(t, err)
		runtime.Gosched()
		time.Sleep(time.Millisecond * 40)
		clientController.AssertNumberOfCalls(t, "ScoreChangedAction", 1)

		scoreClient.On("GetStudentScore", uint32(event2.StudentId), int(event2.DisciplineId), int(event2.LessonId)).
			Once().
			Return(disciplineScore2, nil)

		// process seconds message in queue
		clientController.On("ScoreChangedAction", chatIds[0], createdMessageIds[0], &disciplineScore2, &previousScore).
			Once().
			Return(nil, createdMessageIds[0])

		clientController.On("ScoreChangedAction", chatIds[1], createdMessageIds[1], &disciplineScore2, &previousScore).
			Once().
			Return(nil, createdMessageIds[1])

		handled := make(chan error, 1)
		go func() { handled <- handler.Handle(&event2) }()
		runtime.Gosched() // wait for async coroutine call
		time.Sleep(time.Millisecond * 100)

		// ensure that the second message is not handled yet (while first iteration isn't finished): it waits for the
		// lock of the score, so it gets the score only after the messages of the first are sent
		scoreClient.AssertNumberOfCalls(t, "GetStudentScore", 1)
		assert.Empty(t, handled)
		clientController.AssertNotCalled(t, "ScoreChangedAction", chatIds[0], createdMessageIds[0], &disciplineScore2, &previousScore)
		clientController.AssertNotCalled(t, "ScoreChangedAction", chatIds[1], createdMessageIds[1], &disciplineScore2, &previousScore)

		// finish handlers from first iteration and expect it will run handlers from second iteration.
		firstMessageSendingWait <- time.Time{}
		firstMessageSendingWait <- time.Time{}

		select {
		case err = <-handled:
			assert.NoError(t, err)
		case <-time.After(asyncWaitTimeout):
			t.Fatal("timed out waiting for the second event")
		}
		// Commit waits for the messages of the second event
		assert.NoError(t, handler.Commit())
		clientController.AssertNumberOfCalls(t, "ScoreChangedAction", 4)
	})
}

func TestScoreChangedEventHandler_Commit(t *testing.T) {
	t.Run("nothing to wait for", func(t *testing.T) {
		handler := &ScoreChangedEventHandler{}
		assert.NoError(t, handler.Commit())
	})

	t.Run("waits until the messages are sent", func(t *testing.T) {
		handler := &ScoreChangedEventHandler{}
		handler.sending.Add(1)
		committed := make(chan error, 1)
		go func() { committed <- handler.Commit() }()

		time.Sleep(time.Millisecond * 40)
		assert.Empty(t, committed)

		handler.sending.Done()
		select {
		case err := <-committed:
			assert.NoError(t, err)
		case <-time.After(asyncWaitTimeout):
			t.Fatal("timed out waiting for Commit")
		}
	})
}
