package framework

import (
	delayedDeleterContracts "github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	scoreApi "github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
)

type ClientControllerInterface interface {
	ExecutableInterface
	delayedDeleterContracts.DeleteHandlerInterface

	ScoreChangedAction(chatId string, previousMessageId string, disciplineScore *scoreApi.DisciplineScore, previousScore *scoreApi.Score) (err error, messageId string)
	WelcomeAuthorizedAction(event *events.UserAuthorizedEvent) error
	LogoutFinishedAction(event *events.UserAuthorizedEvent) error
}
