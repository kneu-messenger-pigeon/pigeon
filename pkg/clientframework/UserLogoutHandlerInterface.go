package clientframework

type UserLogoutHandlerInterface interface {
	Handle(clientUserId string) error
}
