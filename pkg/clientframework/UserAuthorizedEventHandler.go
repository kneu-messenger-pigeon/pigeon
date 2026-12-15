package clientframework

import (
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"log/slog"
	"time"
)

// UserAuthorizedEventHandler binds the logins to the chats once they are confirmed (Confirm), and
// applies the logouts.
type UserAuthorizedEventHandler struct {
	clientName       string
	repository       UserRepositoryInterface
	pendingStorage   PendingAuthorizationStorageInterface
	log              *slog.Logger
	serviceContainer *ServiceContainer
}

// UserAuthorizationConfirmerInterface confirms a login in the client.
type UserAuthorizationConfirmerInterface interface {
	Confirm(clientUserId string, code string) (models.LoginConfirmResult, error)
}

// confirmWaitAttempts and confirmWaitInterval bound how long Confirm waits for a login that the authorizer
// has sent but this client has not received yet: the student can open the bot quicker than the event comes.
var confirmWaitAttempts = 10
var confirmWaitInterval = 500 * time.Millisecond

func (handler *UserAuthorizedEventHandler) GetExpectedMessageKey() string {
	return events.UserAuthorizedEventName
}

func (handler *UserAuthorizedEventHandler) GetExpectedEventType() any {
	return &events.UserAuthorizedEvent{}
}

func (handler *UserAuthorizedEventHandler) Commit() error {
	return handler.repository.Commit()
}

func (handler *UserAuthorizedEventHandler) Handle(s any) error {
	event := s.(*events.UserAuthorizedEvent)
	if event.Client != handler.clientName {
		return nil
	}

	// a logout, which this client sends itself (UserLogoutHandler)
	if event.StudentId == 0 {
		return handler.authorize(event)
	}

	if event.ConfirmationCodeHash == "" {
		// sent by an older authorizer
		handler.log.Warn("login without a confirmation code dropped")
		return nil
	}

	// a login waits until the user confirms it from the chat that asked for the login link
	return handler.pendingStorage.Save(event)
}

// Confirm binds the login of the confirmation code if the code comes from the chat that asked for the login.
// The code reaches the user only through the redirect after their own login at KNEU, so a login link passed
// to another student binds nothing: that student confirms from their own chat, and the login is dropped.
func (handler *UserAuthorizedEventHandler) Confirm(clientUserId string, code string) (models.LoginConfirmResult, error) {
	codeHash := events.ConfirmationCodeHash(code)
	event, err := handler.pendingStorage.Take(codeHash)
	for attempt := 1; err == nil && event == nil && attempt < confirmWaitAttempts; attempt++ {
		time.Sleep(confirmWaitInterval)
		event, err = handler.pendingStorage.Take(codeHash)
	}

	if err != nil {
		return models.LoginNotFound, err
	}

	if event == nil {
		loginNotFoundCount.Inc()
		return models.LoginNotFound, nil
	}

	if event.ClientUserId != clientUserId {
		loginOfOtherChatCount.Inc()
		return models.LoginOfOtherChat, nil
	}

	loginConfirmedCount.Inc()
	return models.LoginConfirmed, handler.authorize(event)
}

// authorize binds the chat of the event to its student, or unbinds it for a logout, and lets the client
// tell the user.
func (handler *UserAuthorizedEventHandler) authorize(event *events.UserAuthorizedEvent) (err error) {
	var hasChanges bool
	err, hasChanges = handler.repository.SaveUser(event.ClientUserId, &models.Student{
		Id:         uint32(event.StudentId),
		LastName:   event.LastName,
		FirstName:  event.FirstName,
		MiddleName: event.MiddleName,
		Gender:     models.Student_GenderType(event.Gender),
	})

	if err == nil && handler.serviceContainer != nil && handler.serviceContainer.ClientController != nil {
		go handler.callControllerAction(event)
	}

	if err == nil && hasChanges {
		if event.StudentId != 0 {
			userCount.Inc()
			loginCount.Inc()
		} else {
			logoutCount.Inc()
			userCount.Dec()
		}
	}

	return err
}

func (handler *UserAuthorizedEventHandler) callControllerAction(event *events.UserAuthorizedEvent) {
	var err error
	if event.StudentId != 0 {
		err = handler.serviceContainer.ClientController.WelcomeAuthorizedAction(event)
		if err != nil {
			welcomeAuthorizedActionErrorCount.Inc()
		}
	} else {
		err = handler.serviceContainer.ClientController.LogoutFinishedAction(event)
	}

	if err != nil {
		// the chat does not get the message of its login or logout
		handler.log.Error("user authorized action failed", "error", err)
	}
}
