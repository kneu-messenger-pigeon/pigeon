package main

import (
	"errors"
	"testing"

	"github.com/h2non/gock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/stretchr/testify/assert"
	tele "gopkg.in/telebot.v4"
)

const testConfirmationCode = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

func sendConfirmCode(telegramController *TelegramController) {
	message := getTestSampleMessage()
	message.Text = startCommand + " " + testConfirmationCode
	telegramController.bot.ProcessUpdate(tele.Update{Message: &message})
}

func TestTelegramController_ConfirmLoginAction(t *testing.T) {
	t.Run("confirmed", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		confirmer := telegramController.authorizationConfirmer.(*mocks.UserAuthorizationConfirmerInterface)
		confirmer.On("Confirm", testTelegramUserIdString, testConfirmationCode).Return(models.LoginConfirmed, nil).Once()

		defer gock.Off()
		NewGock().Times(0)

		// the welcome is sent by WelcomeAuthorizedAction, once the student is saved; nothing asks for the
		// student of the chat (the confirmation comes before authMiddleware)
		sendConfirmCode(telegramController)

		assert.NoError(t, lastTelegramErr)
		assert.True(t, gock.IsDone())
	})

	for name, result := range map[string]models.LoginConfirmResult{
		"ComposeLoginNotFoundMessage":    models.LoginNotFound,
		"ComposeLoginOfOtherChatMessage": models.LoginOfOtherChat,
	} {
		t.Run(name, func(t *testing.T) {
			telegramController := CreateTelegramController(t)

			confirmer := telegramController.authorizationConfirmer.(*mocks.UserAuthorizationConfirmerInterface)
			confirmer.On("Confirm", testTelegramUserIdString, testConfirmationCode).Return(result, nil).Once()

			composer := telegramController.composer.(*mocks.MessageComposerInterface)
			composer.On(name).Return(nil, testMessageText).Once()

			defer gock.Off()
			NewGock().Times(1).Post("/sendMessage").JSON(map[string]interface{}{
				"chat_id":    testTelegramUserIdString,
				"parse_mode": "Markdown",
				"text":       testMessageText,
			}).Reply(200).JSON(sendMessageSuccessResponse)

			sendConfirmCode(telegramController)

			assert.NoError(t, lastTelegramErr)
			assert.True(t, gock.IsDone())
		})
	}

	t.Run("confirm_error", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		expectedError := errors.New("expected error")
		confirmer := telegramController.authorizationConfirmer.(*mocks.UserAuthorizationConfirmerInterface)
		confirmer.On("Confirm", testTelegramUserIdString, testConfirmationCode).Return(models.LoginNotFound, expectedError).Once()

		defer gock.Off()
		NewGock().Times(0)

		sendConfirmCode(telegramController)

		assert.Equal(t, expectedError, GetEndClearLastTelegramError())
		assert.True(t, gock.IsDone())
	})

	t.Run("compose_error", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		confirmer := telegramController.authorizationConfirmer.(*mocks.UserAuthorizationConfirmerInterface)
		confirmer.On("Confirm", testTelegramUserIdString, testConfirmationCode).Return(models.LoginNotFound, nil).Once()

		expectedError := errors.New("expected error")
		composer := telegramController.composer.(*mocks.MessageComposerInterface)
		composer.On("ComposeLoginNotFoundMessage").Return(expectedError, "").Once()

		defer gock.Off()
		NewGock().Times(0)

		sendConfirmCode(telegramController)

		assert.Equal(t, expectedError, GetEndClearLastTelegramError())
		assert.True(t, gock.IsDone())
	})
}

func TestConfirmLoginMiddleware(t *testing.T) {
	bot, _ := tele.NewBot(testPref)

	// Payload as telebot sets it for a command: the text after "/command" and one space
	cases := []struct {
		text, payload  string
		isConfirmation bool
	}{
		{startCommand + " " + testConfirmationCode, testConfirmationCode, true},
		// the reply keyboard button of anonymous users
		{startCommand + " Запустити!", "Запустити!", false},
		{startCommand, "", false},
		// a code with a wrong length or alphabet, or not after /start
		{startCommand + " ABCDEFGHIJKLMNOPQRSTUVWXY", "ABCDEFGHIJKLMNOPQRSTUVWXY", false},
		{startCommand + " abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnopqrstuvwxyz", false},
		{listCommand + " " + testConfirmationCode, testConfirmationCode, false},
		{testConfirmationCode, "", false},
		{startCommand + "@other_bot " + testConfirmationCode, testConfirmationCode, false},
	}

	for _, testCase := range cases {
		t.Run(testCase.text, func(t *testing.T) {
			message := getTestSampleMessage()
			message.Text, message.Payload = testCase.text, testCase.payload

			var called string
			handler := confirmLoginMiddleware(func(c tele.Context) error {
				called = "confirm"
				return nil
			})(func(c tele.Context) error {
				called = "next"
				return nil
			})

			assert.NoError(t, handler(bot.NewContext(tele.Update{Message: &message})))
			if testCase.isConfirmation {
				assert.Equal(t, "confirm", called)
			} else {
				assert.Equal(t, "next", called)
			}
		})
	}

	t.Run("callback", func(t *testing.T) {
		var called string
		handler := confirmLoginMiddleware(func(c tele.Context) error {
			called = "confirm"
			return nil
		})(func(c tele.Context) error {
			called = "next"
			return nil
		})

		assert.NoError(t, handler(bot.NewContext(tele.Update{Callback: &tele.Callback{}})))
		assert.Equal(t, "next", called)
	})
}
