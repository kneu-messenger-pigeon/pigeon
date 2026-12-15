package clientframework

import (
	"bytes"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
	"io"
	"testing"
	"time"
)

func TestUserAuthorizedEventHandler_GetExpectedMessageKey(t *testing.T) {
	handler := &UserAuthorizedEventHandler{}
	assert.Equal(t, events.UserAuthorizedEventName, handler.GetExpectedMessageKey())
}

func TestUserAuthorizedEventHandler_GetExpectedEventType(t *testing.T) {
	handler := &UserAuthorizedEventHandler{}
	assert.IsType(t, &events.UserAuthorizedEvent{}, handler.GetExpectedEventType())
}

func TestUserAuthorizedEventHandler_Handle(t *testing.T) {
	clientUserId := "test-client-id"

	t.Run("login_waits_for_confirmation", func(t *testing.T) {
		userRepository := mocks.NewUserRepositoryInterface(t)
		pendingStorage := mocks.NewPendingAuthorizationStorageInterface(t)

		handler := UserAuthorizedEventHandler{
			log:            logging.NewWithoutTime(&bytes.Buffer{}),
			clientName:     testClientName,
			repository:     userRepository,
			pendingStorage: pendingStorage,
			serviceContainer: &ServiceContainer{
				ClientController: mocks.NewClientControllerInterface(t),
			},
		}

		event := testLoginEvent(clientUserId)
		pendingStorage.On("Save", event).Return(nil).Once()

		assert.NoError(t, handler.Handle(event))
		userRepository.AssertNumberOfCalls(t, "SaveUser", 0)
	})

	t.Run("login_save_error", func(t *testing.T) {
		pendingStorage := mocks.NewPendingAuthorizationStorageInterface(t)
		handler := UserAuthorizedEventHandler{
			log:            logging.NewWithoutTime(&bytes.Buffer{}),
			clientName:     testClientName,
			repository:     mocks.NewUserRepositoryInterface(t),
			pendingStorage: pendingStorage,
		}

		event := testLoginEvent(clientUserId)
		expectedError := errors.New("expected error")
		pendingStorage.On("Save", event).Return(expectedError).Once()

		assert.Equal(t, expectedError, handler.Handle(event))
	})

	t.Run("login_without_confirmation_code", func(t *testing.T) {
		out := &bytes.Buffer{}
		handler := UserAuthorizedEventHandler{
			log:            logging.NewWithoutTime(out),
			clientName:     testClientName,
			repository:     mocks.NewUserRepositoryInterface(t),
			pendingStorage: mocks.NewPendingAuthorizationStorageInterface(t),
		}

		event := testLoginEvent(clientUserId)
		event.ConfirmationCodeHash = ""

		assert.NoError(t, handler.Handle(event))
		assert.Equal(t, `{"level":"WARN","msg":"login without a confirmation code dropped"}`+"\n", out.String())
	})

	t.Run("other_client", func(t *testing.T) {
		handler := UserAuthorizedEventHandler{
			log:            logging.NewWithoutTime(&bytes.Buffer{}),
			clientName:     testClientName,
			repository:     mocks.NewUserRepositoryInterface(t),
			pendingStorage: mocks.NewPendingAuthorizationStorageInterface(t),
		}

		event := testLoginEvent(clientUserId)
		event.Client = "other-client"

		assert.NoError(t, handler.Handle(event))
	})

	t.Run("success_logout", func(t *testing.T) {
		clientController := mocks.NewClientControllerInterface(t)
		userRepository := mocks.NewUserRepositoryInterface(t)

		out := newChanWriter()
		handler := UserAuthorizedEventHandler{
			log:        logging.NewWithoutTime(out),
			clientName: testClientName,
			repository: userRepository,
			serviceContainer: &ServiceContainer{
				ClientController: clientController,
			},
		}

		expectedStudent := &models.Student{
			Id:         uint32(0),
			LastName:   "",
			FirstName:  "",
			MiddleName: "",
			Gender:     models.Student_UNKNOWN,
		}

		event := &events.UserAuthorizedEvent{
			Client:       testClientName,
			ClientUserId: clientUserId,
			StudentId:    uint(expectedStudent.Id),
			LastName:     expectedStudent.LastName,
			FirstName:    expectedStudent.FirstName,
			MiddleName:   expectedStudent.MiddleName,
			Gender:       events.Gender(expectedStudent.Gender),
		}

		userRepository.On("SaveUser", clientUserId, expectedStudent).Return(nil, true)

		expectedError := errors.New("expected error")
		clientController.On("LogoutFinishedAction", event).Return(expectedError)
		err := handler.Handle(event)
		assert.NoError(t, err)

		// wait for async coroutine call
		assert.Equal(t, `{"level":"ERROR","msg":"user authorized action failed","error":"expected error"}`+"\n", out.next(t))
		clientController.AssertNumberOfCalls(t, "WelcomeAuthorizedAction", 0)
	})
}

func TestUserAuthorizedEventHandler_Commit(t *testing.T) {
	userRepository := mocks.NewUserRepositoryInterface(t)
	handler := &UserAuthorizedEventHandler{
		repository: userRepository,
	}

	expectedError := errors.New("expected error")
	userRepository.On("Commit").Return(expectedError)

	actualError := handler.Commit()
	assert.Error(t, actualError)
	assert.Equal(t, expectedError, actualError)
}

func testLoginEvent(clientUserId string) *events.UserAuthorizedEvent {
	return &events.UserAuthorizedEvent{
		Client:               testClientName,
		ClientUserId:         clientUserId,
		StudentId:            999,
		LastName:             "Потапенко",
		FirstName:            "Андрій",
		MiddleName:           "Петрович",
		Gender:               events.Male,
		ConfirmationCodeHash: events.ConfirmationCodeHash(testConfirmationCode),
	}
}

const testConfirmationCode = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

var testLoginStudent = &models.Student{
	Id:         999,
	LastName:   "Потапенко",
	FirstName:  "Андрій",
	MiddleName: "Петрович",
	Gender:     models.Student_MALE,
}

func TestUserAuthorizedEventHandler_Confirm(t *testing.T) {
	clientUserId := "test-client-id"
	codeHash := events.ConfirmationCodeHash(testConfirmationCode)

	defer func(attempts int, interval time.Duration) {
		confirmWaitAttempts, confirmWaitInterval = attempts, interval
	}(confirmWaitAttempts, confirmWaitInterval)
	confirmWaitAttempts, confirmWaitInterval = 3, time.Millisecond

	newHandler := func(t *testing.T, out io.Writer) (*UserAuthorizedEventHandler, *mocks.UserRepositoryInterface, *mocks.PendingAuthorizationStorageInterface, *mocks.ClientControllerInterface) {
		userRepository := mocks.NewUserRepositoryInterface(t)
		pendingStorage := mocks.NewPendingAuthorizationStorageInterface(t)
		clientController := mocks.NewClientControllerInterface(t)
		return &UserAuthorizedEventHandler{
			log:              logging.NewWithoutTime(out),
			clientName:       testClientName,
			repository:       userRepository,
			pendingStorage:   pendingStorage,
			serviceContainer: &ServiceContainer{ClientController: clientController},
		}, userRepository, pendingStorage, clientController
	}

	t.Run("confirmed", func(t *testing.T) {
		out := newChanWriter()
		handler, userRepository, pendingStorage, clientController := newHandler(t, out)

		event := testLoginEvent(clientUserId)
		pendingStorage.On("Take", codeHash).Return(event, nil).Once()
		userRepository.On("SaveUser", clientUserId, testLoginStudent).Return(nil, true).Once()
		welcomeError := errors.New("expected welcome error")
		clientController.On("WelcomeAuthorizedAction", event).Return(welcomeError).Once()

		result, err := handler.Confirm(clientUserId, testConfirmationCode)
		assert.NoError(t, err)
		assert.Equal(t, models.LoginConfirmed, result)

		// the welcome is sent asynchronously
		assert.Equal(t, `{"level":"ERROR","msg":"user authorized action failed","error":"expected welcome error"}`+"\n", out.next(t))
	})

	t.Run("confirmed_on_a_later_attempt", func(t *testing.T) {
		out := newChanWriter()
		handler, userRepository, pendingStorage, clientController := newHandler(t, out)

		event := testLoginEvent(clientUserId)
		pendingStorage.On("Take", codeHash).Return(nil, nil).Twice()
		pendingStorage.On("Take", codeHash).Return(event, nil).Once()
		userRepository.On("SaveUser", clientUserId, testLoginStudent).Return(nil, false).Once()
		clientController.On("WelcomeAuthorizedAction", event).Return(errors.New("sent")).Once()

		result, err := handler.Confirm(clientUserId, testConfirmationCode)
		assert.NoError(t, err)
		assert.Equal(t, models.LoginConfirmed, result)
		assert.Equal(t, `{"level":"ERROR","msg":"user authorized action failed","error":"sent"}`+"\n", out.next(t))
	})

	t.Run("save_error", func(t *testing.T) {
		handler, userRepository, pendingStorage, _ := newHandler(t, &bytes.Buffer{})

		expectedError := errors.New("expected error")
		pendingStorage.On("Take", codeHash).Return(testLoginEvent(clientUserId), nil).Once()
		userRepository.On("SaveUser", clientUserId, testLoginStudent).Return(expectedError, false).Once()

		result, err := handler.Confirm(clientUserId, testConfirmationCode)
		assert.Equal(t, expectedError, err)
		assert.Equal(t, models.LoginConfirmed, result)
	})

	// a login link that someone passed to another student: that student confirms from their own chat
	t.Run("login_of_other_chat", func(t *testing.T) {
		handler, userRepository, pendingStorage, _ := newHandler(t, &bytes.Buffer{})

		pendingStorage.On("Take", codeHash).Return(testLoginEvent("chat-that-asked-for-the-link"), nil).Once()

		result, err := handler.Confirm(clientUserId, testConfirmationCode)
		assert.NoError(t, err)
		assert.Equal(t, models.LoginOfOtherChat, result)
		userRepository.AssertNumberOfCalls(t, "SaveUser", 0)
	})

	t.Run("not_found", func(t *testing.T) {
		handler, _, pendingStorage, _ := newHandler(t, &bytes.Buffer{})

		pendingStorage.On("Take", codeHash).Return(nil, nil).Times(3)

		result, err := handler.Confirm(clientUserId, testConfirmationCode)
		assert.NoError(t, err)
		assert.Equal(t, models.LoginNotFound, result)
	})

	t.Run("storage_error", func(t *testing.T) {
		handler, _, pendingStorage, _ := newHandler(t, &bytes.Buffer{})

		expectedError := errors.New("expected error")
		pendingStorage.On("Take", codeHash).Return(nil, expectedError).Once()

		result, err := handler.Confirm(clientUserId, testConfirmationCode)
		assert.Equal(t, expectedError, err)
		assert.Equal(t, models.LoginNotFound, result)
	})
}
