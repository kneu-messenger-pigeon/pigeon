package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/h2non/gock"
	authorizerMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/authorizerclient/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	scoreMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/scoreclient/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"golang.org/x/time/rate"
	tele "gopkg.in/telebot.v4"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testTelegramURL = "http://telegram.test"
const testTelegramToken = "_TEST-token_"
const testTelegramUserId = int64(1238989)
const testTelegramUserIdString = "1238989"
const testTelegramSendMessageId = 99123456
const testTelegramIncomingMessageId = 123

var testPref = tele.Settings{
	Token:   testTelegramToken,
	URL:     testTelegramURL,
	Offline: true,
	Poller: &tele.LongPoller{
		Timeout: time.Minute,
	},
	ParseMode:   tele.ModeMarkdown,
	Synchronous: true,
}

func getTestSampleMessage() tele.Message {
	return tele.Message{
		ID:   testTelegramIncomingMessageId,
		Text: "",
		Sender: &tele.User{
			ID: testTelegramUserId,
		},
		Chat: &tele.Chat{
			ID:   testTelegramUserId,
			Type: tele.ChatPrivate,
		},
	}
}

var sampleStudent = &models.Student{
	Id:         uint32(999),
	LastName:   "Потапенко",
	FirstName:  "Андрій",
	MiddleName: "Петрович",
	Gender:     models.Student_MALE,
}

var testMessageText = "test-message ! 0101"

var sendMessageSuccessResponse = map[string]interface{}{
	"ok": true,
	"result": map[string]interface{}{
		"message_id": testTelegramSendMessageId,
	},
}

var lastTelegramErr error

func NewGock() *gock.Request {
	return gock.New(testTelegramURL + "/" + "bot" + testTelegramToken)
}

func CreateTelegramController(t *testing.T) (telegramController *TelegramController) {
	testPref.OnError = func(err error, c tele.Context) {
		lastTelegramErr = err
	}
	bot, _ := tele.NewBot(testPref)

	defer gock.Off()
	NewGock().Times(0)

	messageCompose := mocks.NewMessageComposerInterface(t)
	messageCompose.On("SetPostFilter", mock.AnythingOfType("func(string) string")).Once().Return()
	messageCompose.On("SetValueEscaper", mock.AnythingOfType("func(string) string")).Once().Return()

	telegramController = &TelegramController{
		log:                            logging.NewWithoutTime(&syncBuffer{}),
		debugLogger:                    &clientframework.DebugLogger{},
		bot:                            bot,
		composer:                       messageCompose,
		userRepository:                 mocks.NewUserRepositoryInterface(t),
		userLogoutHandler:              mocks.NewUserLogoutHandlerInterface(t),
		authorizerClient:               authorizerMocks.NewClientInterface(t),
		authorizationConfirmer:         mocks.NewUserAuthorizationConfirmerInterface(t),
		scoreClient:                    scoreMocks.NewClientInterface(t),
		welcomeAnonymousDelayedDeleter: mocks.NewDeleterInterface(t),
		rateLimiter:                    newSendRateLimiter(),
	}
	telegramController.Init()

	assert.True(t, gock.IsDone())

	t.Cleanup(func() {
		assert.NoError(t, lastTelegramErr)
	})

	return
}

// logTo makes the controller log to the buffer that it returns, as records with no time. The debug logger stays
// disabled, as without DEBUG=true.
func logTo(telegramController *TelegramController) *syncBuffer {
	out := &syncBuffer{}
	telegramController.log = logging.NewWithoutTime(out)
	return out
}

// logWithDebugTo makes the controller and its debug logger log to the buffer that it returns, as DEBUG=true does.
func logWithDebugTo(telegramController *TelegramController) *syncBuffer {
	out := logTo(telegramController)
	telegramController.debugLogger = clientframework.NewDebugLogger(telegramController.log, true)
	return out
}

func GetEndClearLastTelegramError() error {
	err := lastTelegramErr
	lastTelegramErr = nil
	return err
}

func TestTelegramController_NotPrivateChat(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		defer gock.Off()
		NewGock().Times(0)

		message := getTestSampleMessage()
		message.Text = startCommand
		message.Chat.Type = tele.ChatGroup

		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})
		assert.NoError(t, lastTelegramErr)
		assert.True(t, gock.IsDone())
	})
}

func TestTelegramController_Init(t *testing.T) {
	telegramController := CreateTelegramController(t)

	markups := &telegramController.markups

	assert.NotEmpty(t, markups.listButton)
	assert.NotEmpty(t, markups.listButton.Unique)

	assert.NotEmpty(t, markups.disciplineButton)
	assert.NotEmpty(t, markups.disciplineButton.Unique)

	assert.NotEmpty(t, markups.logoutUserReplyMarkup)
	assert.NotEmpty(t, markups.logoutUserReplyMarkup.ReplyKeyboard)
	assert.True(t, strings.HasPrefix(markups.logoutUserReplyMarkup.ReplyKeyboard[0][0].Text, startCommand))

	assert.NotEmpty(t, markups.authorizedUserReplyMarkup)
	assert.True(t, strings.HasPrefix(markups.authorizedUserReplyMarkup.ReplyKeyboard[0][0].Text, listCommand))

	assert.NotEmpty(t, markups.disciplineScoreReplyMarkup)
	assert.True(t, strings.HasPrefix(markups.authorizedUserReplyMarkup.ReplyKeyboard[0][0].Text, listCommand))
}

func TestTelegramController_ResetAction(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		userLogoutHandler := telegramController.userLogoutHandler.(*mocks.UserLogoutHandlerInterface)
		userLogoutHandler.On("Handle", testTelegramUserIdString).Return(nil).Once()

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()

		defer gock.Off()
		NewGock().Times(0)

		message := getTestSampleMessage()
		message.Text = resetCommand

		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})
		assert.NoError(t, lastTelegramErr)
		assert.True(t, gock.IsDone())
	})
}

func TestTelegramController_WelcomeAnonymousAction(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		testAuthUrl := "http://auth.kneu.test/oauth"
		expireAt := time.Date(2024, 3, 24, 16, 25, 0, 0, time.Local)
		messageData := models.WelcomeAnonymousMessageData{
			AuthUrl:  testAuthUrl,
			ExpireAt: expireAt,
		}

		telegramController := CreateTelegramController(t)

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(nil).Once()

		authorizerClient := telegramController.authorizerClient.(*authorizerMocks.ClientInterface)
		authorizerClient.On("GetAuthUrl", testTelegramUserIdString, "https://t.me/?start").Return(testAuthUrl, expireAt, nil)

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeWelcomeAnonymousMessage", messageData).Return(nil, testMessageText)

		expectedTask := &contracts.DeleteTask{
			ScheduledAt: expireAt.Unix(),
			MessageId:   testTelegramSendMessageId,
			ChatId:      testTelegramUserId,
		}
		delayedDeleter := telegramController.welcomeAnonymousDelayedDeleter.(*mocks.DeleterInterface)
		delayedDeleter.On("AddToQueue", expectedTask).Return(nil)

		sendMessageRequest := map[string]interface{}{
			"chat_id":         testTelegramUserIdString,
			"parse_mode":      "Markdown",
			"reply_markup":    toJson(telegramController.markups.logoutUserReplyMarkup),
			"protect_content": "true",
			"text":            testMessageText,
		}

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(sendMessageRequest).
			Reply(200).JSON(sendMessageSuccessResponse)

		message := getTestSampleMessage()
		message.Text = startCommand

		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})

		assert.NoError(t, lastTelegramErr)
		assert.True(t, gock.IsDone())
	})

	t.Run("telegramErr", func(t *testing.T) {
		testAuthUrl := "http://auth.kneu.test/oauth"
		expireAt := time.Date(2024, 3, 24, 16, 25, 0, 0, time.Local)
		messageData := models.WelcomeAnonymousMessageData{
			AuthUrl:  testAuthUrl,
			ExpireAt: expireAt,
		}

		telegramController := CreateTelegramController(t)

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(nil).Once()

		authorizerClient := telegramController.authorizerClient.(*authorizerMocks.ClientInterface)
		authorizerClient.On("GetAuthUrl", testTelegramUserIdString, "https://t.me/?start").Return(testAuthUrl, expireAt, nil)

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeWelcomeAnonymousMessage", messageData).Return(nil, testMessageText)

		sendMessageRequest := map[string]interface{}{
			"chat_id":         testTelegramUserIdString,
			"parse_mode":      "Markdown",
			"reply_markup":    toJson(telegramController.markups.logoutUserReplyMarkup),
			"protect_content": "true",
			"text":            testMessageText,
		}

		errorText := "example-test-error"

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(sendMessageRequest).
			Reply(400).JSON(map[string]interface{}{
			"ok":          false,
			"error_code":  400,
			"description": errorText,
		})

		message := getTestSampleMessage()
		message.Text = startCommand

		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})

		runtime.Gosched()

		assert.Error(t, GetEndClearLastTelegramError())
		assert.True(t, gock.IsDone())
	})

	t.Run("ComposeWelcomeAnonymousMessageError", func(t *testing.T) {
		testAuthUrl := "http://auth.kneu.test/oauth"
		expireAt := time.Date(2024, 3, 24, 16, 25, 0, 0, time.Local)
		messageData := models.WelcomeAnonymousMessageData{
			AuthUrl:  testAuthUrl,
			ExpireAt: expireAt,
		}
		expectedError := errors.New("expected error")

		telegramController := CreateTelegramController(t)

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(nil).Once()

		authorizerClient := telegramController.authorizerClient.(*authorizerMocks.ClientInterface)
		authorizerClient.On("GetAuthUrl", testTelegramUserIdString, "https://t.me/?start").Return(testAuthUrl, expireAt, nil)

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeWelcomeAnonymousMessage", messageData).Return(expectedError, "")

		defer gock.Off()
		NewGock().Times(0)

		message := getTestSampleMessage()
		message.Text = startCommand

		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})

		assert.Equal(t, expectedError, GetEndClearLastTelegramError())
		assert.True(t, gock.IsDone())
	})

	t.Run("authUrlError", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		expectedError := errors.New("expected error")

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(nil).Once()

		authorizerClient := telegramController.authorizerClient.(*authorizerMocks.ClientInterface)
		authorizerClient.On("GetAuthUrl", testTelegramUserIdString, "https://t.me/?start").Return("", time.Time{}, expectedError)

		defer gock.Off()
		NewGock().Times(0)

		out := logTo(telegramController)

		message := getTestSampleMessage()
		message.Text = startCommand

		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})

		assert.Equal(t, expectedError, GetEndClearLastTelegramError())
		assert.Contains(t, out.String(), `{"level":"WARN","msg":"auth url request failed","error":"expected error"}`+"\n")
		assert.True(t, gock.IsDone())
	})

}

func TestTelegramController_HandleDeleteTask(t *testing.T) {
	executeHandleDeleteMessage := func(deleteMessageSuccessResponse map[string]interface{}) error {
		expectedTask := &contracts.DeleteTask{
			ScheduledAt: time.Now().Unix(),
			MessageId:   123456,
			ChatId:      98789,
		}

		telegramController := CreateTelegramController(t)

		expectedDeleteMessageJson := map[string]interface{}{
			"chat_id":    strconv.Itoa(int(expectedTask.ChatId)),
			"message_id": strconv.Itoa(int(expectedTask.MessageId)),
		}

		defer gock.Off()
		NewGock().Times(1).Post("/deleteMessage").JSON(expectedDeleteMessageJson).
			Reply(200).JSON(deleteMessageSuccessResponse)

		return telegramController.HandleDeleteTask(expectedTask)
	}

	t.Run("success", func(t *testing.T) {
		deleteMessageSuccessResponse := map[string]interface{}{
			"ok":     true,
			"result": true,
		}
		err := executeHandleDeleteMessage(deleteMessageSuccessResponse)
		assert.NoError(t, err)
	})

	t.Run("error", func(t *testing.T) {
		deleteMessageSuccessResponse := map[string]interface{}{
			"ok":          false,
			"error_code":  400,
			"description": "errorText",
		}
		err := executeHandleDeleteMessage(deleteMessageSuccessResponse)
		assert.Error(t, err)

	})

	t.Run("chat blocked the bot", func(t *testing.T) {
		err := executeHandleDeleteMessage(map[string]interface{}{
			"ok":          false,
			"error_code":  403,
			"description": "Forbidden: bot was blocked by the user",
		})
		// the delayed deleter logs no failure
		assert.NoError(t, err)
	})
}

func TestTelegramController_WelcomeAuthorizedAction(t *testing.T) {
	messageData := models.UserAuthorizedMessageData{
		StudentMessageData: models.StudentMessageData{
			NamePrefix: "Пане",
			Name:       "",
		},
	}

	telegramController := CreateTelegramController(t)

	expectedJson := map[string]interface{}{
		"chat_id":      testTelegramUserIdString,
		"parse_mode":   "Markdown",
		"reply_markup": toJson(telegramController.markups.authorizedUserReplyMarkup),
		"text":         testMessageText,
	}

	event := &events.UserAuthorizedEvent{
		Client:       "test",
		ClientUserId: testTelegramUserIdString,
		StudentId:    1234,
		LastName:     "",
		FirstName:    "",
		MiddleName:   "",
		Gender:       0,
	}

	t.Run("success", func(t *testing.T) {
		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(&models.Student{}).Once()

		messageCompose := mocks.NewMessageComposerInterface(t)
		messageCompose.On("ComposeWelcomeAuthorizedMessage", messageData).Return(nil, testMessageText)

		telegramController.composer = messageCompose
		telegramController.userRepository = userRepository

		defer gock.Off()
		NewGock().Times(1).
			Post("/sendMessage").JSON(expectedJson).
			Reply(200).JSON(sendMessageSuccessResponse)

		err := telegramController.WelcomeAuthorizedAction(event)

		assert.NoError(t, err)
		assert.True(t, gock.IsDone())
	})

	t.Run("composeMessageError", func(t *testing.T) {
		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(&models.Student{}).Once()

		expectedError := errors.New("expected error")

		messageCompose := mocks.NewMessageComposerInterface(t)
		messageCompose.On("ComposeWelcomeAuthorizedMessage", messageData).Return(expectedError, "")

		telegramController.composer = messageCompose
		telegramController.userRepository = userRepository

		defer gock.Off()
		NewGock().Times(0).
			Post("/sendMessage").JSON(expectedJson).
			Reply(200).JSON(sendMessageSuccessResponse)

		err := telegramController.WelcomeAuthorizedAction(event)

		assert.Error(t, err)
		assert.Equal(t, expectedError, err)
		assert.True(t, gock.IsDone())
	})

	t.Run("telegramError", func(t *testing.T) {
		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(&models.Student{}).Once()

		messageCompose := mocks.NewMessageComposerInterface(t)
		messageCompose.On("ComposeWelcomeAuthorizedMessage", messageData).Return(nil, testMessageText)

		telegramController.composer = messageCompose
		telegramController.userRepository = userRepository
		out := logTo(telegramController)

		errorText := "example-test-error"

		defer gock.Off()
		NewGock().Times(1).
			Post("/sendMessage").JSON(expectedJson).
			Reply(400).JSON(map[string]interface{}{
			"ok":          false,
			"error_code":  400,
			"description": errorText,
		})

		err := telegramController.WelcomeAuthorizedAction(event)
		assert.Error(t, err)
		// the layout of the text, not its words and numbers
		assert.Equal(
			t,
			`{"level":"WARN","msg":"welcome message send failed","error":"telegram: `+errorText+` (400)","text":"xxxx-xxxxxxx ! 0000"}`+"\n",
			out.String(),
		)
		assert.NotContains(t, out.String(), testMessageText)
		assert.True(t, gock.IsDone())
	})

	t.Run("chat blocked the bot", func(t *testing.T) {
		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(&models.Student{}).Once()

		messageCompose := mocks.NewMessageComposerInterface(t)
		messageCompose.On("ComposeWelcomeAuthorizedMessage", messageData).Return(nil, testMessageText)

		telegramController.composer = messageCompose
		telegramController.userRepository = userRepository
		out := logTo(telegramController)

		defer gock.Off()
		NewGock().Times(1).
			Post("/sendMessage").JSON(expectedJson).
			Reply(403).JSON(map[string]interface{}{
			"ok":          false,
			"error_code":  403,
			"description": "Forbidden: bot was blocked by the user",
		})

		err := telegramController.WelcomeAuthorizedAction(event)

		// nothing can be told to the chat: clientframework logs no failure
		assert.NoError(t, err)
		assert.Empty(t, out.String())
		assert.True(t, gock.IsDone())
	})

	t.Run("rateLimiterExceeds", func(t *testing.T) {
		originalRateLimiter := telegramController.rateLimiter
		telegramController.rateLimiter = rate.NewLimiter(rate.Every(time.Minute), 0)
		defer func() {
			telegramController.rateLimiter = originalRateLimiter
		}()

		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(&models.Student{}).Once()

		messageCompose := mocks.NewMessageComposerInterface(t)
		messageCompose.On("ComposeWelcomeAuthorizedMessage", messageData).Return(nil, testMessageText)

		telegramController.composer = messageCompose
		telegramController.userRepository = userRepository

		defer gock.Off()
		NewGock().Times(0).
			Post("/sendMessage").JSON(expectedJson).
			Reply(200).JSON(sendMessageSuccessResponse)

		err := telegramController.WelcomeAuthorizedAction(event)

		assert.Error(t, err)
		assert.ErrorContains(t, err, "rate: Wait(n=1) exceeds limiter's burst")
		assert.True(t, gock.IsDone())
	})

	t.Run("TooManyRequestErrorAndSuccessRetry", func(t *testing.T) {
		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(&models.Student{}).Once()

		messageCompose := mocks.NewMessageComposerInterface(t)
		messageCompose.On("ComposeWelcomeAuthorizedMessage", messageData).Return(nil, testMessageText)

		telegramController.composer = messageCompose
		telegramController.userRepository = userRepository

		defer gock.Off()
		NewGock().Times(1).
			Post("/sendMessage").JSON(expectedJson).
			Reply(429).JSON(
			map[string]interface{}{
				"ok":          false,
				"error_code":  429,
				"description": "Too Many Requests: retry after 1",
				"parameters": map[string]interface{}{
					"retry_after": 1,
				},
			},
		)

		NewGock().Times(1).
			Post("/sendMessage").JSON(expectedJson).
			Reply(200).JSON(sendMessageSuccessResponse)

		start := time.Now()
		err := telegramController.WelcomeAuthorizedAction(event)
		duration := time.Since(start)

		assert.NoError(t, err)
		assert.Greater(t, duration, time.Second)
		assert.True(t, gock.IsDone())
	})

	t.Run("TooManyRequestErrorAndReachRetryLimit", func(t *testing.T) {
		userRepository := mocks.NewUserRepositoryInterface(t)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(&models.Student{}).Once()

		messageCompose := mocks.NewMessageComposerInterface(t)
		messageCompose.On("ComposeWelcomeAuthorizedMessage", messageData).Return(nil, testMessageText)

		telegramController.composer = messageCompose
		telegramController.userRepository = userRepository

		defer gock.Off()
		NewGock().Times(sendRetryCount).
			Post("/sendMessage").JSON(expectedJson).
			Reply(429).JSON(
			map[string]interface{}{
				"ok":          false,
				"error_code":  429,
				"description": "Too Many Requests: retry after 1",
				"parameters": map[string]interface{}{
					"retry_after": 1,
				},
			},
		)

		start := time.Now()
		err := telegramController.WelcomeAuthorizedAction(event)
		duration := time.Since(start)

		assert.Error(t, err)
		assert.ErrorAs(t, err, &tele.FloodError{})
		assert.Greater(t, duration, time.Duration(sendRetryCount)*time.Second)
		assert.True(t, gock.IsDone())
	})
}

func TestTelegramController_LogoutFinishedAction(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeLogoutFinishedMessage").Return(nil, testMessageText)

		expectedJson := map[string]interface{}{
			"chat_id":      testTelegramUserIdString,
			"parse_mode":   "Markdown",
			"reply_markup": toJson(telegramController.markups.logoutUserReplyMarkup),
			"text":         testMessageText,
		}

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(expectedJson).
			Reply(200).JSON(sendMessageSuccessResponse)

		event := &events.UserAuthorizedEvent{
			Client:       "test",
			ClientUserId: testTelegramUserIdString,
			StudentId:    0,
			LastName:     "",
			FirstName:    "",
			MiddleName:   "",
			Gender:       0,
		}

		err := telegramController.LogoutFinishedAction(event)

		assert.NoError(t, err)
		assert.True(t, gock.IsDone())
	})

	t.Run("error", func(t *testing.T) {
		expectedError := errors.New("expected error")

		telegramController := CreateTelegramController(t)

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeLogoutFinishedMessage").Return(expectedError, "")

		defer gock.Off()
		NewGock().Times(0)

		event := &events.UserAuthorizedEvent{
			Client:       "test",
			ClientUserId: testTelegramUserIdString,
			StudentId:    0,
			LastName:     "",
			FirstName:    "",
			MiddleName:   "",
			Gender:       0,
		}

		err := telegramController.LogoutFinishedAction(event)

		assert.Error(t, err)
		assert.Equal(t, expectedError, err)

		assert.True(t, gock.IsDone())
	})

	t.Run("error_send", func(t *testing.T) {
		errorText := "Bad Request: can't parse entities"
		expectedError := errors.New("telegram: " + errorText + " (400)")

		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeLogoutFinishedMessage").Return(nil, testMessageText)

		expectedJson := map[string]interface{}{
			"chat_id":      testTelegramUserIdString,
			"parse_mode":   "Markdown",
			"reply_markup": toJson(telegramController.markups.logoutUserReplyMarkup),
			"text":         testMessageText,
		}

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(expectedJson).
			Reply(400).
			JSON(map[string]interface{}{
				"ok":          false,
				"error_code":  400,
				"description": errorText,
			})

		event := &events.UserAuthorizedEvent{
			Client:       "test",
			ClientUserId: testTelegramUserIdString,
			StudentId:    0,
			LastName:     "",
			FirstName:    "",
			MiddleName:   "",
			Gender:       0,
		}

		err := telegramController.LogoutFinishedAction(event)

		assert.Error(t, err)
		assert.EqualError(t, err, expectedError.Error())
		// the layout of the text, not its words and numbers
		assert.Equal(
			t,
			`{"level":"WARN","msg":"logout message send failed","error":"telegram: `+errorText+` (400)","text":"xxxx-xxxxxxx ! 0000"}`+"\n",
			out.String(),
		)
		assert.NotContains(t, out.String(), testMessageText)

		assert.True(t, gock.IsDone())
	})

	// the logout that handleTelegramError starts for a chat that blocked the bot
	t.Run("chat blocked the bot", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeLogoutFinishedMessage").Return(nil, testMessageText)

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").
			Reply(403).
			JSON(map[string]interface{}{
				"ok":          false,
				"error_code":  403,
				"description": "Forbidden: bot was blocked by the user",
			})

		err := telegramController.LogoutFinishedAction(&events.UserAuthorizedEvent{
			Client:       "test",
			ClientUserId: testTelegramUserIdString,
			StudentId:    0,
		})

		// nothing can be told to the chat: clientframework logs no failure
		assert.NoError(t, err)
		assert.Empty(t, out.String())
		assert.True(t, gock.IsDone())
	})
}

func TestTelegramController_DisciplinesListAction(t *testing.T) {
	disciplines := scoreapi.DisciplineScoreResults{
		{
			Discipline: scoreapi.Discipline{
				Id:   100,
				Name: "Капітал!",
			},
			ScoreRating: scoreapi.ScoreRating{
				Total:         17,
				StudentsCount: 25,
				Rating:        8,
				MinTotal:      10,
				MaxTotal:      20,
			},
		},
		{
			Discipline: scoreapi.Discipline{
				Id:   110,
				Name: "Гроші та лихварство",
			},
			ScoreRating: scoreapi.ScoreRating{
				Total:         12,
				StudentsCount: 25,
				Rating:        12,
				MinTotal:      7,
				MaxTotal:      17,
			},
		},
	}

	t.Run("success", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()

		scoreClient := telegramController.scoreClient.(*scoreMocks.ClientInterface)
		scoreClient.On("GetStudentDisciplines", sampleStudent.Id).Return(disciplines, nil)

		messageData := models.DisciplinesListMessageData{
			StudentMessageData: models.NewStudentMessageData(sampleStudent),
			Disciplines:        disciplines,
			SupportInfo:        SupportInfo,
		}

		replyMarkup := &tele.ReplyMarkup{
			OneTimeKeyboard: true,
			InlineKeyboard:  make([][]tele.InlineButton, len(disciplines)),
		}
		for i, discipline := range disciplines {
			replyMarkup.InlineKeyboard[i] = []tele.InlineButton{
				{
					Unique: telegramController.markups.disciplineButton.Unique,
					Data:   strconv.Itoa(discipline.Discipline.Id),
					Text:   discipline.Discipline.Name,
				},
			}
		}
		ProcessReplyMarkup(replyMarkup)

		expectedMessageSend := map[string]interface{}{
			"chat_id":      testTelegramUserIdString,
			"parse_mode":   "Markdown",
			"reply_markup": toJson(replyMarkup),
			"text":         testMessageText,
		}

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeDisciplinesListMessage", messageData).Return(nil, testMessageText)

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(expectedMessageSend).
			Reply(200).JSON(sendMessageSuccessResponse)

		message := getTestSampleMessage()
		message.Text = listCommand

		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})

		assert.True(t, gock.IsDone())
	})

	t.Run("error", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		expectedError := errors.New("expected error")

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()

		scoreClient := telegramController.scoreClient.(*scoreMocks.ClientInterface)
		scoreClient.On("GetStudentDisciplines", sampleStudent.Id).Return(disciplines, nil)

		messageData := models.DisciplinesListMessageData{
			StudentMessageData: models.NewStudentMessageData(sampleStudent),
			Disciplines:        disciplines,
			SupportInfo:        SupportInfo,
		}

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeDisciplinesListMessage", messageData).Return(expectedError, "")

		defer gock.Off()
		NewGock().Post("/sendMessage").Times(0)

		message := getTestSampleMessage()
		message.Text = listCommand

		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})

		assert.Equal(t, expectedError, GetEndClearLastTelegramError())
		assert.True(t, gock.IsDone())
	})
}

func TestTelegramController_DisciplineScoresAction(t *testing.T) {
	disciplineId := 199

	discipline := scoreapi.DisciplineScoreResult{
		Discipline: scoreapi.Discipline{
			Id:   disciplineId,
			Name: "Капітал!",
		},
		ScoreRating: scoreapi.ScoreRating{
			Total:         17,
			StudentsCount: 25,
			Rating:        8,
			MinTotal:      10,
			MaxTotal:      20,
		},
		Scores: []scoreapi.Score{
			{
				Lesson: scoreapi.Lesson{
					Id:   245,
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore: floatPointer(4.5),
				IsAbsent:   true,
			},
		},
	}

	t.Run("success", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()

		scoreClient := telegramController.scoreClient.(*scoreMocks.ClientInterface)
		scoreClient.On("GetStudentDiscipline", sampleStudent.Id, disciplineId).Return(discipline, nil)

		messageData := models.DisciplinesScoresMessageData{
			StudentMessageData: models.NewStudentMessageData(sampleStudent),
			Discipline:         discipline,
		}
		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeDisciplineScoresMessage", messageData).Return(nil, testMessageText)

		replyMarkup := &tele.ReplyMarkup{
			OneTimeKeyboard: true,
			InlineKeyboard: [][]tele.InlineButton{
				{
					*telegramController.markups.listButton,
				},
			},
		}
		ProcessReplyMarkup(replyMarkup)

		expectedJson := map[string]interface{}{
			"chat_id":      testTelegramUserIdString,
			"parse_mode":   "Markdown",
			"reply_markup": toJson(replyMarkup),
			"text":         testMessageText,
		}

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(expectedJson).
			Reply(200).JSON(sendMessageSuccessResponse)

		cbData := fmt.Sprintf(`%s|%d`, telegramController.markups.disciplineButton.CallbackUnique(), disciplineId)

		message := getTestSampleMessage()
		message.Text = ""

		telegramController.bot.ProcessUpdate(tele.Update{
			Message: &message,
			Callback: &tele.Callback{
				Data:   cbData,
				Sender: message.Sender,
			},
		})

		assert.True(t, gock.IsDone())
	})

	t.Run("failedToParseEntityError", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		out := logTo(telegramController)

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()

		scoreClient := telegramController.scoreClient.(*scoreMocks.ClientInterface)
		scoreClient.On("GetStudentDiscipline", sampleStudent.Id, disciplineId).Return(discipline, nil)

		messageData := models.DisciplinesScoresMessageData{
			StudentMessageData: models.NewStudentMessageData(sampleStudent),
			Discipline:         discipline,
		}
		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeDisciplineScoresMessage", messageData).Return(nil, testMessageText)

		replyMarkup := &tele.ReplyMarkup{
			OneTimeKeyboard: true,
			InlineKeyboard: [][]tele.InlineButton{
				{
					*telegramController.markups.listButton,
				},
			},
		}
		ProcessReplyMarkup(replyMarkup)

		expectedJson := map[string]interface{}{
			"chat_id":      testTelegramUserIdString,
			"parse_mode":   "Markdown",
			"reply_markup": toJson(replyMarkup),
			"text":         testMessageText,
		}

		errorText := "Bad Request: can't parse entities: Can't find end of Underline entity at byte offset 143"

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(expectedJson).
			Reply(400).
			JSON(map[string]interface{}{
				"ok":          false,
				"error_code":  400,
				"description": errorText,
			})

		cbData := fmt.Sprintf(`%s|%d`, telegramController.markups.disciplineButton.CallbackUnique(), disciplineId)

		message := getTestSampleMessage()
		message.Text = ""

		telegramController.bot.ProcessUpdate(tele.Update{
			Message: &message,
			Callback: &tele.Callback{
				Data:   cbData,
				Sender: message.Sender,
			},
		})

		assert.True(t, gock.IsDone())
		assert.Error(t, GetEndClearLastTelegramError())

		assert.Regexp(
			t,
			`^\{"level":"WARN","msg":"discipline scores send failed","error":"telegram: `+errorText+` \(400\)","text":"xxxx-xxxxxxx ! 0000"\}\n`+
				// the record of the update
				`\{"level":"DEBUG","msg":"update handled","update_id":0,"update":"callback discipline\|199","chat_id":1238989,`+
				`"took":"[^"]+","trace":"[^"]+","student_id":999,"error":"telegram: `+errorText+` \(400\)"\}\n$`,
			out.String(),
		)
	})

	t.Run("messageNotModifiedError", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		expectedError := errors.New("expected error")

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()

		scoreClient := telegramController.scoreClient.(*scoreMocks.ClientInterface)
		scoreClient.On("GetStudentDiscipline", sampleStudent.Id, disciplineId).Return(scoreapi.DisciplineScoreResult{}, expectedError)

		out := logTo(telegramController)

		expectedJson := map[string]interface{}{
			"chat_id":      testTelegramUserIdString,
			"message_id":   strconv.Itoa(testTelegramIncomingMessageId),
			"reply_markup": "{}",
		}

		defer gock.Off()
		NewGock().Post("/sendMessage").Times(0)

		NewGock().
			Post("/editMessageReplyMarkup").JSON(expectedJson).Times(1).
			Reply(400).
			JSON(map[string]interface{}{
				"ok":          false,
				"error_code":  400,
				"description": "Bad Request: message is not modified",
			})

		button := telegramController.markups.disciplineButton.With(strconv.Itoa(disciplineId))
		ProcessInlineButton(button)

		message := getTestSampleMessage()
		message.Text = ""

		telegramController.bot.ProcessUpdate(tele.Update{
			Message: &message,
			Callback: &tele.Callback{
				Data:   button.Data,
				Sender: message.Sender,
			},
		})

		assert.Equal(t, expectedError, GetEndClearLastTelegramError())
		assert.True(t, gock.IsDone())
		assert.Contains(t, out.String(), `{"level":"WARN","msg":"reply markup not removed","error":"telegram: message is not modified (400)"}`+"\n")
	})
}

func TestTelegramController_ScoreChangedAction(t *testing.T) {
	telegramController := CreateTelegramController(t)

	discipline := scoreapi.Discipline{
		Id:   12,
		Name: "Капітал!",
	}

	// input values
	disciplineScore := &scoreapi.DisciplineScore{
		Discipline: discipline,
		Score: scoreapi.Score{
			Lesson: scoreapi.Lesson{
				Id:   150,
				Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
				Type: scoreapi.LessonType{
					Id:        5,
					ShortName: "МК",
					LongName:  "Модульний контроль.",
				},
			},
			FirstScore: floatPointer(2.5),
		},
	}

	previousScore := &scoreapi.Score{}

	//
	disciplineButton := telegramController.markups.disciplineButton.With(strconv.Itoa(disciplineScore.Discipline.Id))
	disciplineButton.Text = disciplineScore.Discipline.Name

	replyMarkup := &tele.ReplyMarkup{
		OneTimeKeyboard: true,
		InlineKeyboard:  [][]tele.InlineButton{{*disciplineButton}},
	}
	ProcessReplyMarkup(replyMarkup)
	replyMarkupJson := toJson(replyMarkup)

	expectedSendMessage := map[string]interface{}{
		"chat_id":      testTelegramUserIdString,
		"parse_mode":   "Markdown",
		"reply_markup": replyMarkupJson,
		"text":         testMessageText,
	}
	//

	messageData := models.ScoreChangedMessageData{
		Discipline: disciplineScore.Discipline,
		Score:      disciplineScore.Score,
		Previous:   *previousScore,
	}

	t.Run("send_new_message", func(t *testing.T) {
		out := logWithDebugTo(telegramController)
		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeScoreChanged", messageData).Return(nil, testMessageText)

		defer gock.Off()
		NewGock().
			Times(1).
			Post("/sendMessage").
			JSON(expectedSendMessage).
			Reply(200).
			JSON(sendMessageSuccessResponse)

		actualErr, actualMessageId := telegramController.ScoreChangedAction(
			testTelegramUserIdString, "", disciplineScore, previousScore,
		)
		assert.NoError(t, actualErr)
		assert.True(t, gock.IsDone())
		assert.Equal(t, strconv.Itoa(testTelegramSendMessageId), actualMessageId)
		assert.Equal(t, `{"level":"DEBUG","msg":"score message sent","chat_id":1238989,"message_id":"99123456"}`+"\n", out.String())
	})

	t.Run("edit_previous_message", func(t *testing.T) {
		var previousChatMessageIdInt = 6655443322
		var previousChatMessageId = strconv.Itoa(previousChatMessageIdInt)

		thisCaseExpectedMessageSend := map[string]interface{}{
			"chat_id":      testTelegramUserIdString,
			"message_id":   previousChatMessageId,
			"parse_mode":   "Markdown",
			"reply_markup": replyMarkupJson,
			"text":         testMessageText,
		}

		runEditScoreFlow := func(t *testing.T) {
			messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
			messageCompose.On("ComposeScoreChanged", messageData).Return(nil, testMessageText)

			actualErr, actualMessageId := telegramController.ScoreChangedAction(
				testTelegramUserIdString, previousChatMessageId, disciplineScore, previousScore,
			)
			assert.NoError(t, actualErr)
			assert.True(t, gock.IsDone())
			assert.Equal(t, previousChatMessageId, actualMessageId)
		}

		t.Run("success", func(t *testing.T) {
			telegramSuccessResponse := map[string]interface{}{
				"ok": true,
				"result": map[string]interface{}{
					"message_id": previousChatMessageIdInt,
				},
			}

			defer gock.Off()
			NewGock().Times(1).Post("/editMessageText").JSON(thisCaseExpectedMessageSend).
				Reply(200).JSON(telegramSuccessResponse)

			out := logWithDebugTo(telegramController)
			runEditScoreFlow(t)
			assert.Equal(t, `{"level":"DEBUG","msg":"score message edited","chat_id":1238989,"message_id":"6655443322"}`+"\n", out.String())
		})

		t.Run("same_content_error", func(t *testing.T) {
			sameContentError := map[string]interface{}{
				"ok":          false,
				"error_code":  400,
				"description": "Bad Request: message is not modified: specified new message content and reply markup are exactly the same as a current content and reply markup of the message",
			}

			defer gock.Off()
			NewGock().Times(1).Post("/editMessageText").JSON(thisCaseExpectedMessageSend).
				Reply(400).JSON(sameContentError)

			// written without DEBUG=true too
			out := logTo(telegramController)
			runEditScoreFlow(t)
			assert.Equal(t, `{"level":"DEBUG","msg":"score message not modified, ignored"}`+"\n", out.String())
		})

	})

	t.Run("delete_previous_message", func(t *testing.T) {
		t.Run("previous_message_exist", func(t *testing.T) {
			var previousChatMessageId = "6655443322"

			expectedJson := map[string]interface{}{
				"chat_id":    testTelegramUserIdString,
				"message_id": previousChatMessageId,
			}

			deleteMessageSuccessResponse := map[string]interface{}{
				"ok":     true,
				"result": true,
			}

			thisCasePreviousScore := &scoreapi.Score{
				FirstScore: floatPointer(2.5),
			}

			thisCaseMessageData := models.ScoreChangedMessageData{
				Discipline: disciplineScore.Discipline,
				Score:      disciplineScore.Score,
				Previous:   *thisCasePreviousScore,
			}

			messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
			messageCompose.On("ComposeScoreChanged", thisCaseMessageData).Return(nil, testMessageText)

			defer gock.Off()
			NewGock().Times(1).Post("/deleteMessage").JSON(expectedJson).
				Reply(200).JSON(deleteMessageSuccessResponse)

			out := logWithDebugTo(telegramController)
			actualErr, actualMessageId := telegramController.ScoreChangedAction(
				testTelegramUserIdString, previousChatMessageId, disciplineScore, thisCasePreviousScore,
			)
			assert.NoError(t, actualErr)
			assert.True(t, gock.IsDone())
			assert.Empty(t, actualMessageId)
			assert.Equal(t, `{"level":"DEBUG","msg":"score message deleted","chat_id":1238989,"message_id":"6655443322"}`+"\n", out.String())
		})

		t.Run("previous_message_no_exist", func(t *testing.T) {
			var previousChatMessageId = ""

			thisCasePreviousScore := &scoreapi.Score{
				FirstScore: floatPointer(2.5),
			}

			thisCaseMessageData := models.ScoreChangedMessageData{
				Discipline: disciplineScore.Discipline,
				Score:      disciplineScore.Score,
				Previous:   *thisCasePreviousScore,
			}

			messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
			messageCompose.On("ComposeScoreChanged", thisCaseMessageData).Return(nil, testMessageText)

			defer gock.Off()
			NewGock().Post("/sendMessage").Times(0)

			actualErr, actualMessageId := telegramController.ScoreChangedAction(
				testTelegramUserIdString, previousChatMessageId, disciplineScore, thisCasePreviousScore,
			)
			assert.NoError(t, actualErr)
			assert.True(t, gock.IsDone())
			assert.Empty(t, actualMessageId)
		})

	})

	t.Run("error", func(t *testing.T) {
		var lastTelegramErr error
		testPref.OnError = func(err error, c tele.Context) {
			lastTelegramErr = err
		}

		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeScoreChanged", messageData).Return(nil, testMessageText)

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(expectedSendMessage).Reply(400)

		out := logWithDebugTo(telegramController)
		actualErr, actualMessageId := telegramController.ScoreChangedAction(
			testTelegramUserIdString, "", disciplineScore, previousScore,
		)
		assert.Error(t, actualErr)
		assert.NoError(t, lastTelegramErr)
		assert.True(t, gock.IsDone())
		assert.Empty(t, actualMessageId)
		// clientframework, which gets the error, logs it
		assert.Empty(t, out.String())
	})

	t.Run("error-bot-blocked-by-user", func(t *testing.T) {
		messageCompose := telegramController.composer.(*mocks.MessageComposerInterface)
		messageCompose.On("ComposeScoreChanged", messageData).Return(nil, testMessageText)

		userLogoutHandler := telegramController.userLogoutHandler.(*mocks.UserLogoutHandlerInterface)
		userLogoutHandler.On("Handle", testTelegramUserIdString).Return(nil).Once()

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").JSON(expectedSendMessage).
			Reply(400).JSON(map[string]interface{}{
			"ok":          false,
			"error_code":  403,
			"description": "Forbidden: bot was blocked by the user",
		})

		out := logWithDebugTo(telegramController)
		actualErr, actualMessageId := telegramController.ScoreChangedAction(
			testTelegramUserIdString, "", disciplineScore, previousScore,
		)
		assert.NoError(t, actualErr)
		assert.True(t, gock.IsDone())
		assert.Empty(t, actualMessageId)
		assert.Equal(t, `{"level":"DEBUG","msg":"chat blocked the bot, logout","chat_id":1238989}`+"\n", out.String())
	})
}

func floatPointer(value float32) *float32 {
	return &value
}

func toJson(v interface{}) string {
	jsonData, _ := json.Marshal(v)
	return string(jsonData)
}

func ProcessReplyMarkup(markup *tele.ReplyMarkup) {
	result := tele.ResultBase{
		ParseMode:   tele.ModeMarkdown,
		ReplyMarkup: markup,
	}
	result.Process(nil)
}

func ProcessInlineButton(button *tele.InlineButton) {
	replyMarkup := &tele.ReplyMarkup{
		OneTimeKeyboard: true,
		InlineKeyboard: [][]tele.InlineButton{
			{*button},
		},
	}
	ProcessReplyMarkup(replyMarkup)

	*button = replyMarkup.InlineKeyboard[0][0]
}

func PrintBodyMatcher(req *http.Request, ereq *gock.Request) (bool, error) {
	fmt.Println(req.URL.String())
	bodyBytes, _ := io.ReadAll(req.Body)
	fmt.Println(string(bodyBytes))

	return true, nil
}

func TestNewSendRateLimiter(t *testing.T) {
	limiter := newSendRateLimiter()

	assert.Equal(t, rate.Limit(30), limiter.Limit())
	assert.Equal(t, 1, limiter.Burst())

	// 31 messages take one second: no more than 30 messages are sent within any second
	start := time.Now()
	var delay time.Duration
	for i := 0; i < sendRateLimit+1; i++ {
		delay = limiter.ReserveN(start, 1).DelayFrom(start)
	}
	assert.InDelta(t, time.Second, delay, float64(time.Millisecond))
}
