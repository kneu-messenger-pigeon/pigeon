package models

// LoginConfirmResult is what the confirmation of a login did (clientframework.UserAuthorizedEventHandler.Confirm).
type LoginConfirmResult int

const (
	// LoginConfirmed: the student is bound to the chat, and the client is told to welcome them.
	LoginConfirmed LoginConfirmResult = iota
	// LoginNotFound: no login waits for the code: it expired or was confirmed already.
	LoginNotFound
	// LoginOfOtherChat: the login was asked for from another chat. It is dropped.
	LoginOfOtherChat
)
