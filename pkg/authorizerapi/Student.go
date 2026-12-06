package authorizerapi

import "github.com/kneu-messenger-pigeon/pigeon/pkg/events"

type Student struct {
	Id         uint
	LastName   string
	FirstName  string
	MiddleName string
	Gender     events.Gender
}
