package clientframework

import "github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"

type MessageComposerInterface interface {
	SetPostFilter(filter func(string) string)
	SetValueEscaper(escaper func(string) string)
	ComposeWelcomeAnonymousMessage(messageData models.WelcomeAnonymousMessageData) (error, string)
	ComposeWelcomeAuthorizedMessage(messageData models.UserAuthorizedMessageData) (error, string)
	ComposeDisciplinesListMessage(messageData models.DisciplinesListMessageData) (error, string)
	ComposeDisciplineScoresMessage(messageData models.DisciplinesScoresMessageData) (error, string)
	ComposeScoreChanged(messageData models.ScoreChangedMessageData) (error, string)
	ComposeLogoutFinishedMessage() (error, string)
	ComposeLoginNotFoundMessage() (error, string)
	ComposeLoginOfOtherChatMessage() (error, string)
}
