package main

import (
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	tele "gopkg.in/telebot.v4"
	"strconv"
)

const contextStudentKey = "student"

func getStudent(c tele.Context) *models.Student {
	student := c.Get(contextStudentKey)
	if student == nil {
		return nil
	}
	return student.(*models.Student)
}

func authMiddleware(userRepository clientframework.UserRepositoryInterface) tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			endStage := getTrace(c).begin("redis_get_student")
			student := userRepository.GetStudent(strconv.FormatInt(c.Sender().ID, 10))
			endStage()

			if student != nil {
				c.Set(contextStudentKey, student)
			}

			return next(c)
		}
	}
}

func onlyAuthorizedMiddleware(anonymousHandler tele.HandlerFunc) tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			if getStudent(c) != nil {
				return next(c)
			}

			// note: UserRepository.GetStudent returns nil on Redis errors too
			getTrace(c).note("anonymous_user")
			return anonymousHandler(c)
		}
	}
}

func onlyPrivateChatMiddleware() tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			if c.Chat().Type == tele.ChatPrivate {
				return next(c)
			}

			getTrace(c).note("ignored_not_private_chat=%s", c.Chat().Type)
			return nil
		}
	}
}

// confirmLoginMiddleware passes a "/start <confirmation code>" message to the confirmation of the login,
// whether the chat is bound or not: a bound chat may log in as another student, and a student who got a
// login link from someone may be bound already. Other "/start" texts (e.g. the button "/start Запустити!")
// go on as before.
func confirmLoginMiddleware(confirmLoginAction tele.HandlerFunc) tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			message := c.Update().Message
			if message != nil && message.Text == startCommand+" "+message.Payload && events.IsConfirmationCode(message.Payload) {
				return confirmLoginAction(c)
			}

			return next(c)
		}
	}
}
