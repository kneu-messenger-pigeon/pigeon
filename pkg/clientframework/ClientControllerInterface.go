package clientframework

import (
	delayedDeleterContracts "github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
)

type ClientControllerInterface interface {
	ExecutableInterface
	delayedDeleterContracts.DeleteHandlerInterface

	ScoreChangedAction(chatId string, previousMessageId string, disciplineScore *scoreapi.DisciplineScore, previousScore *scoreapi.Score) (err error, messageId string)
	WelcomeAuthorizedAction(event *events.UserAuthorizedEvent) error
	LogoutFinishedAction(event *events.UserAuthorizedEvent) error
}
