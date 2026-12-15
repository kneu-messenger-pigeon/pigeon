package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/h2non/gock"
	authorizerMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/authorizerclient/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	scoreMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/scoreclient/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"golang.org/x/time/rate"
	tele "gopkg.in/telebot.v4"
)

func setTestVar[T any](t *testing.T, variable *T, value T) {
	original := *variable
	*variable = value
	t.Cleanup(func() {
		*variable = original
	})
}

func TestUpdateAttrs(t *testing.T) {
	bot := &tele.Bot{}
	attrs := func(update tele.Update) []any {
		return updateAttrs(bot.NewContext(update))
	}
	expected := func(id int, update string, chatId int64) []any {
		return []any{"update_id", id, "update", update, "chat_id", chatId}
	}

	message := getTestSampleMessage()

	message.Text = listCommand + " Мої результати"
	assert.Equal(t, expected(7, "message /list", 1238989), attrs(tele.Update{ID: 7, Message: &message}))

	message.Text = "Привіт, мій пароль 123"
	assert.Equal(t, expected(7, "message text(22 chars)", 1238989), attrs(tele.Update{ID: 7, Message: &message}))

	message.Text = ""
	assert.Equal(t, expected(7, "message without text", 1238989), attrs(tele.Update{ID: 7, Message: &message}))

	// callback after routing by telebot
	assert.Equal(t, expected(8, "callback discipline|199", 1238989), attrs(tele.Update{
		ID: 8, Callback: &tele.Callback{Unique: "discipline", Data: "199", Message: &message, Sender: message.Sender},
	}))

	// raw callback, as received from Telegram
	assert.Equal(t, expected(8, "callback discipline|199", 1238989), attrs(tele.Update{
		ID: 8, Callback: &tele.Callback{Data: "\fdiscipline|199", Message: &message, Sender: message.Sender},
	}))

	// callback without message: chat is taken from the sender
	assert.Equal(t, expected(9, "callback x", 1238989), attrs(tele.Update{
		ID: 9, Callback: &tele.Callback{Data: "x", Sender: message.Sender},
	}))

	assert.Equal(t, expected(10, "other", 0), attrs(tele.Update{ID: 10}))
}

func TestLogThrottle(t *testing.T) {
	throttle := newLogThrottle(time.Millisecond * 50)

	allowed, suppressed := throttle.allow("a")
	assert.True(t, allowed)
	assert.Equal(t, 0, suppressed)

	allowed, _ = throttle.allow("a")
	assert.False(t, allowed)
	allowed, _ = throttle.allow("a")
	assert.False(t, allowed)

	// another kind is not throttled
	allowed, _ = throttle.allow("b")
	assert.True(t, allowed)

	time.Sleep(time.Millisecond * 60)
	allowed, suppressed = throttle.allow("a")
	assert.True(t, allowed)
	assert.Equal(t, 2, suppressed)

	var nilThrottle *logThrottle
	allowed, suppressed = nilThrottle.allow("a")
	assert.True(t, allowed)
	assert.Equal(t, 0, suppressed)
}

func TestUpdateTrace(t *testing.T) {
	t.Run("nil_safe", func(t *testing.T) {
		var trace *updateTrace
		assert.NotPanics(t, func() {
			trace.begin("stage")()
			trace.add("stage", time.Second)
			trace.note("note %d", 1)
		})
		assert.Nil(t, getTrace(nil))
	})

	t.Run("summary", func(t *testing.T) {
		trace := &updateTrace{}
		trace.add("first", time.Millisecond*1500)
		trace.add("second", time.Microsecond*15)
		trace.note("items=%d", 3)
		trace.begin("third")

		assert.Equal(t, "first=1.5s second=15µs current_stage=third items=3", trace.summary())
	})

	t.Run("record_args", func(t *testing.T) {
		trace := &updateTrace{attrs: []any{"update_id", 7}, start: time.Now()}
		trace.note("items=%d", 3)

		args := trace.recordArgs("student_id", 999)

		assert.Len(t, args, 8)
		assert.Equal(t, []any{"update_id", 7, "took"}, args[:3])
		assert.Regexp(t, `^[0-9.]+(µs|ms|s)$`, args[3])
		assert.Equal(t, []any{"trace", "items=3", "student_id", 999}, args[4:])
		// the attributes of the update stay as they were, for the next record
		assert.Equal(t, []any{"update_id", 7}, trace.attrs)
	})
}

type roundTripperFunc func(request *http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func TestTelegramApiLogger(t *testing.T) {
	const token = "123:secret-token"

	newRequest := func(method string, body string) *http.Request {
		request, _ := http.NewRequest(
			http.MethodPost, "https://api.telegram.test/bot"+token+"/"+method, bytes.NewBufferString(body),
		)
		return request
	}

	newResponse := func(statusCode int, body string) *http.Response {
		return &http.Response{StatusCode: statusCode, Body: io.NopCloser(strings.NewReader(body))}
	}

	t.Run("error_response", func(t *testing.T) {
		setTestVar(t, &diagnosticLogInterval, time.Millisecond*100)

		out := &bytes.Buffer{}
		errorBody := `{"ok":false,"error_code":409,"description":"Conflict: terminated by other getUpdates request; make sure that only one bot instance is running"}`
		logger := newTelegramApiLogger(roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			return newResponse(http.StatusConflict, errorBody), nil
		}), logging.NewWithoutTime(out), token)

		errorCount := telegramApiErrorCounter("getUpdates").Get()

		response, err := logger.RoundTrip(newRequest("getUpdates", `{"offset":"1","timeout":"30"}`))
		assert.NoError(t, err)

		// the response body is still readable by telebot
		body, _ := io.ReadAll(response.Body)
		assert.Equal(t, errorBody, string(body))

		record := `\{"level":"WARN","msg":"telegram api error response","method":"getUpdates","status":409,` +
			`"description":"Conflict: terminated by other getUpdates request; make sure that only one bot instance is running",` +
			`"took":"[^"]+"`
		assert.Regexp(t, `^`+record+`\}\n$`, out.String())
		assert.Equal(t, errorCount+1, telegramApiErrorCounter("getUpdates").Get())

		// the poller repeats the failed request in a loop: the same errors are throttled
		out.Reset()
		for i := 0; i < 3; i++ {
			_, _ = logger.RoundTrip(newRequest("getUpdates", `{}`))
		}
		assert.Empty(t, out.String())
		assert.Equal(t, errorCount+4, telegramApiErrorCounter("getUpdates").Get())

		// the next record after the interval counts those left out
		time.Sleep(time.Millisecond * 110)
		_, _ = logger.RoundTrip(newRequest("getUpdates", `{}`))
		assert.Regexp(t, `^`+record+`,"suppressed":3\}\n$`, out.String())
	})

	t.Run("error_response_with_chat_and_retry_after", func(t *testing.T) {
		out := &bytes.Buffer{}
		logger := newTelegramApiLogger(roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			return newResponse(
				http.StatusTooManyRequests,
				`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 17","parameters":{"retry_after":17}}`,
			), nil
		}), logging.NewWithoutTime(out), token)

		_, err := logger.RoundTrip(newRequest("sendMessage", `{"chat_id":"1238989","text":"test"}`))
		assert.NoError(t, err)
		assert.Regexp(
			t,
			`^\{"level":"WARN","msg":"telegram api error response","method":"sendMessage","chat_id":1238989,"status":429,`+
				`"description":"Too Many Requests: retry after 17","retry_in":"17s","took":"[^"]+"\}\n$`,
			out.String(),
		)
	})

	t.Run("not_json_error_response", func(t *testing.T) {
		out := &bytes.Buffer{}
		logger := newTelegramApiLogger(roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			return newResponse(http.StatusBadGateway, `<html>502 Bad Gateway</html>`), nil
		}), logging.NewWithoutTime(out), token)

		_, err := logger.RoundTrip(newRequest("sendMessage", `not json`))
		assert.NoError(t, err)
		assert.Regexp(
			t,
			`^\{"level":"WARN","msg":"telegram api error response","method":"sendMessage","status":502,`+
				`"response":"<html>502 Bad Gateway</html>","took":"[^"]+"\}\n$`,
			out.String(),
		)
	})

	t.Run("transport_error_with_token_redacted", func(t *testing.T) {
		out := &bytes.Buffer{}
		logger := newTelegramApiLogger(roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			return nil, errors.New("dial " + request.URL.String() + ": i/o timeout")
		}), logging.NewWithoutTime(out), token)

		_, err := logger.RoundTrip(newRequest("getUpdates", `{}`))
		assert.Error(t, err)
		assert.Regexp(
			t,
			`^\{"level":"WARN","msg":"telegram api call failed","method":"getUpdates",`+
				`"error":"dial https://api.telegram.test/bot<token>/getUpdates: i/o timeout","took":"[^"]+"\}\n$`,
			out.String(),
		)
		assert.NotContains(t, out.String(), token)
	})

	t.Run("canceled_on_stop_is_not_logged", func(t *testing.T) {
		out := &bytes.Buffer{}
		logger := newTelegramApiLogger(roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			return nil, context.Canceled
		}), logging.NewWithoutTime(out), token)

		_, err := logger.RoundTrip(newRequest("getUpdates", `{}`))
		assert.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, out.String())
	})

	t.Run("read_error_response", func(t *testing.T) {
		out := &bytes.Buffer{}
		logger := newTelegramApiLogger(roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(failingReader{})}, nil
		}), logging.NewWithoutTime(out), token)

		response, err := logger.RoundTrip(newRequest("sendMessage", `{}`))
		assert.Nil(t, response)
		assert.EqualError(t, err, "read failed")
		assert.Regexp(
			t,
			`^\{"level":"WARN","msg":"telegram api response not read","method":"sendMessage","status":502,`+
				`"error":"read failed","took":"[^"]+"\}\n$`,
			out.String(),
		)
	})

	t.Run("success", func(t *testing.T) {
		setTestVar(t, &slowTelegramApiCall, time.Hour)

		out := &bytes.Buffer{}
		logger := newTelegramApiLogger(roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			return newResponse(http.StatusOK, `{"ok":true}`), nil
		}), logging.NewWithoutTime(out), token)

		_, err := logger.RoundTrip(newRequest("sendMessage", `{}`))
		assert.NoError(t, err)
		assert.Empty(t, out.String())
	})

	t.Run("slow_success", func(t *testing.T) {
		setTestVar(t, &slowTelegramApiCall, time.Nanosecond)

		out := &bytes.Buffer{}
		logger := newTelegramApiLogger(roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			time.Sleep(time.Millisecond)
			return newResponse(http.StatusOK, `{"ok":true}`), nil
		}), logging.NewWithoutTime(out), token)

		_, err := logger.RoundTrip(newRequest("sendMessage", `{"chat_id":"5"}`))
		assert.NoError(t, err)
		assert.Regexp(
			t, `^\{"level":"WARN","msg":"telegram api slow response","method":"sendMessage","chat_id":5,"took":"[^"]+"\}\n$`,
			out.String(),
		)

		// long polling is slow by design
		out.Reset()
		_, err = logger.RoundTrip(newRequest("getUpdates", `{}`))
		assert.NoError(t, err)
		assert.Empty(t, out.String())
	})

	t.Run("http_client", func(t *testing.T) {
		client := newTelegramHttpClient(logging.NewWithoutTime(&bytes.Buffer{}), token)
		assert.Equal(t, time.Minute, client.Timeout)
		assert.IsType(t, &telegramApiLogger{}, client.Transport)
	})
}

func TestTelegramController_UpdateDiagnostics(t *testing.T) {
	disciplines := scoreapi.DisciplineScoreResults{
		{Discipline: scoreapi.Discipline{Id: 100, Name: "Капітал!"}},
		{Discipline: scoreapi.Discipline{Id: 110, Name: "Гроші та лихварство"}},
	}

	t.Run("list_success", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		telegramController.userRepository.(*mocks.UserRepositoryInterface).
			On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()
		telegramController.scoreClient.(*scoreMocks.ClientInterface).
			On("GetStudentDisciplines", sampleStudent.Id).Return(disciplines, nil)
		telegramController.composer.(*mocks.MessageComposerInterface).
			On("ComposeDisciplinesListMessage", mock.Anything).Return(nil, testMessageText)

		defer gock.Off()
		NewGock().Times(1).Post("/sendMessage").Reply(200).JSON(sendMessageSuccessResponse)

		message := getTestSampleMessage()
		message.Text = listCommand + " Мої результати"
		telegramController.bot.ProcessUpdate(tele.Update{ID: 501, Message: &message})

		assert.True(t, gock.IsDone())

		assert.Regexp(
			t,
			`^\{"level":"DEBUG","msg":"update handled","update_id":501,"update":"message /list","chat_id":1238989,"took":"[^"]+",`+
				`"trace":"redis_get_student=\S+ score_api=\S+ compose=\S+ rate_limit_wait=\S+ telegram_send=\S+ `+
				`action=DisciplinesListAction disciplines=2 text_length=19","student_id":999\}\n$`,
			out.String(),
		)
	})

	t.Run("list_score_api_error", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		telegramController.userRepository.(*mocks.UserRepositoryInterface).
			On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()
		telegramController.scoreClient.(*scoreMocks.ClientInterface).
			On("GetStudentDisciplines", sampleStudent.Id).
			Return(nil, errors.New(`Get "http://score-api/v1/students/999/disciplines?`+testTelegramToken+`": EOF`))

		defer gock.Off()
		NewGock().Times(0)

		message := getTestSampleMessage()
		message.Text = listCommand
		telegramController.bot.ProcessUpdate(tele.Update{ID: 502, Message: &message})

		assert.Error(t, GetEndClearLastTelegramError())

		outString := out.String()
		assert.Regexp(
			t,
			`^\{"level":"DEBUG","msg":"update handled","update_id":502,"update":"message /list","chat_id":1238989,"took":"[^"]+",`+
				`"trace":"redis_get_student=\S+ score_api=\S+ action=DisciplinesListAction","student_id":999,`+
				`"error":"Get \\"http://score-api/v1/students/999/disciplines\?<token>\\": EOF"\}\n$`,
			outString,
		)
		assert.NotContains(t, outString, "telegram_send=")
		assert.NotContains(t, outString, testTelegramToken)
	})

	t.Run("scores_api_error_removes_reply_markup", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		telegramController.userRepository.(*mocks.UserRepositoryInterface).
			On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()
		telegramController.scoreClient.(*scoreMocks.ClientInterface).
			On("GetStudentDiscipline", sampleStudent.Id, 199).
			Return(scoreapi.DisciplineScoreResult{}, errors.New("API error: discipline not found"))

		defer gock.Off()
		NewGock().Times(1).Post("/editMessageReplyMarkup").Reply(200).JSON(sendMessageSuccessResponse)

		message := getTestSampleMessage()
		telegramController.bot.ProcessUpdate(tele.Update{
			ID:      503,
			Message: &message,
			Callback: &tele.Callback{
				Data:    "\f" + telegramController.markups.disciplineButton.Unique + "|199",
				Message: &message,
				Sender:  message.Sender,
			},
		})

		assert.True(t, gock.IsDone())
		assert.Error(t, GetEndClearLastTelegramError())
		assert.Regexp(
			t,
			`^\{"level":"DEBUG","msg":"update handled","update_id":503,"update":"callback discipline\|199","chat_id":1238989,`+
				`"took":"[^"]+","trace":"redis_get_student=\S+ score_api=\S+ remove_reply_markup=\S+ `+
				`action=DisciplineScoresAction reply_markup_removed","student_id":999,"error":"API error: discipline not found"\}\n$`,
			out.String(),
		)
	})

	t.Run("not_private_chat", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		message := getTestSampleMessage()
		message.Text = listCommand
		message.Chat.Type = tele.ChatGroup
		telegramController.bot.ProcessUpdate(tele.Update{ID: 504, Message: &message})

		assert.Regexp(
			t,
			`^\{"level":"DEBUG","msg":"update handled","update_id":504,"update":"message /list","chat_id":1238989,`+
				`"took":"[^"]+","trace":"ignored_not_private_chat=group","student_id":0\}\n$`,
			out.String(),
		)
	})

	t.Run("anonymous_user", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		telegramController.userRepository.(*mocks.UserRepositoryInterface).
			On("GetStudent", testTelegramUserIdString).Return(nil).Once()
		telegramController.authorizerClient.(*authorizerMocks.ClientInterface).
			On("GetAuthUrl", testTelegramUserIdString, mock.Anything).
			Return("", time.Time{}, errors.New("authorizer is down"))

		message := getTestSampleMessage()
		message.Text = listCommand
		telegramController.bot.ProcessUpdate(tele.Update{ID: 505, Message: &message})

		assert.Error(t, GetEndClearLastTelegramError())
		assert.Regexp(
			t,
			`^\{"level":"WARN","msg":"auth url request failed","error":"authorizer is down"\}\n`+
				`\{"level":"DEBUG","msg":"update handled","update_id":505,"update":"message /list","chat_id":1238989,"took":"[^"]+",`+
				`"trace":"redis_get_student=\S+ authorizer_api=\S+ anonymous_user action=WelcomeAnonymousAction","student_id":0,`+
				`"error":"authorizer is down"\}\n$`,
			out.String(),
		)
	})

	t.Run("slow_update_is_reported_while_in_progress", func(t *testing.T) {
		setTestVar(t, &slowUpdateThreshold, time.Millisecond*20)

		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		telegramController.userRepository.(*mocks.UserRepositoryInterface).
			On("GetStudent", testTelegramUserIdString).Return(sampleStudent).Once()
		telegramController.scoreClient.(*scoreMocks.ClientInterface).
			On("GetStudentDisciplines", sampleStudent.Id).
			After(time.Millisecond*200).
			Return(nil, errors.New("timeout"))

		slowUpdateCount := SlowUpdateCount.Get()

		message := getTestSampleMessage()
		message.Text = listCommand
		telegramController.bot.ProcessUpdate(tele.Update{ID: 506, Message: &message})

		assert.Error(t, GetEndClearLastTelegramError())

		assert.Regexp(
			t,
			`(?m)^\{"level":"WARN","msg":"update still in progress","update_id":506,"update":"message /list","chat_id":1238989,`+
				`"took":"[^"]+","trace":"redis_get_student=\S+ current_stage=score_api action=DisciplinesListAction"\}$`,
			out.String(),
		)
		assert.Equal(t, slowUpdateCount+1, SlowUpdateCount.Get())
	})

	t.Run("unhandled_callback", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		out := logTo(telegramController)

		message := getTestSampleMessage()
		unhandledCallbackCount := UnhandledCallbackCount.Get()

		for _, data := range []string{
			"\f" + telegramController.markups.disciplineButton.Unique + "|199",
			"\f" + telegramController.markups.listButton.Unique,
		} {
			assert.True(t, telegramController.inspectIncomingUpdate(&tele.Update{
				ID: 507, Callback: &tele.Callback{Data: data, Message: &message, Sender: message.Sender},
			}))
		}
		assert.Empty(t, out.String())
		assert.Equal(t, unhandledCallbackCount, UnhandledCallbackCount.Get())

		for _, data := range []string{"\fold_button|1", "legacy"} {
			assert.True(t, telegramController.inspectIncomingUpdate(&tele.Update{
				ID: 508, Callback: &tele.Callback{Data: data, Message: &message, Sender: message.Sender},
			}))
		}
		assert.Equal(
			t,
			`{"level":"WARN","msg":"callback without a handler, ignored","update_id":508,"update":"callback old_button|1","chat_id":1238989}`+"\n"+
				`{"level":"WARN","msg":"callback without a handler, ignored","update_id":508,"update":"callback legacy","chat_id":1238989}`+"\n",
			out.String(),
		)
		assert.Equal(t, unhandledCallbackCount+2, UnhandledCallbackCount.Get())

		// messages are passed to the debug logger only
		out = logTo(telegramController)
		message.Text = listCommand
		assert.True(t, telegramController.inspectIncomingUpdate(&tele.Update{ID: 509, Message: &message}))
		assert.Empty(t, out.String())

		out = logWithDebugTo(telegramController)
		assert.True(t, telegramController.inspectIncomingUpdate(&tele.Update{ID: 509, Message: &message}))
		assert.Equal(
			t, `{"level":"DEBUG","msg":"update received","update_id":509,"update":"message /list","chat_id":1238989}`+"\n", out.String(),
		)
	})

	t.Run("rate_limiter_wait", func(t *testing.T) {
		setTestVar(t, &slowRateLimiterWait, time.Millisecond*10)

		telegramController := CreateTelegramController(t)
		telegramController.rateLimiter = rate.NewLimiter(rate.Every(time.Millisecond*50), 1)
		out := logTo(telegramController)

		defer gock.Off()
		NewGock().Times(2).Post("/sendMessage").Reply(200).JSON(sendMessageSuccessResponse)

		trace := &updateTrace{}
		for i := 0; i < 2; i++ {
			_, err := telegramController.send(trace, tele.ChatID(testTelegramUserId), testMessageText)
			assert.NoError(t, err)
		}

		assert.True(t, gock.IsDone())
		assert.Regexp(t, `^\{"level":"WARN","msg":"send waited for the rate limiter","took":"[^"]+","waiting":0\}\n$`, out.String())
		assert.Equal(t, int64(0), sendWaitingCount.Load())
		assert.Equal(t, 4, strings.Count(trace.summary(), "="), trace.summary())
	})
}

func TestDiagnosticsEdgeCases(t *testing.T) {
	t.Run("append_suppressed", func(t *testing.T) {
		assert.Equal(t, []any{"limit", "chat"}, appendSuppressed([]any{"limit", "chat"}, 0))
		assert.Equal(t, []any{"limit", "chat", "suppressed", 3}, appendSuppressed([]any{"limit", "chat"}, 3))
	})

	t.Run("token_redactor", func(t *testing.T) {
		assert.Equal(t, "bot/getMe", newTokenRedactor("").Replace("bot/getMe"))
		assert.Equal(t, "bot<token>/getMe", newTokenRedactor("123:abc").Replace("bot123:abc/getMe"))
	})

	t.Run("telegram_error_attrs", func(t *testing.T) {
		// long not JSON body is truncated
		assert.Equal(t, []any{"response", strings.Repeat("x", 200)}, telegramErrorAttrs([]byte(strings.Repeat("x", 250))))
		// JSON without description
		assert.Equal(t, []any{"response", `{"ok":false}`}, telegramErrorAttrs([]byte(`{"ok":false}`)))
		assert.Equal(
			t, []any{"description", "Bad Request: chat not found"},
			telegramErrorAttrs([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`)),
		)
	})

	t.Run("request_chat_id", func(t *testing.T) {
		newRequest := func(body io.Reader) *http.Request {
			request, _ := http.NewRequest(http.MethodPost, "https://api.telegram.test/bot1/sendMessage", body)
			return request
		}
		chatId := func(request *http.Request) []any {
			id, ok := requestChatId(request)
			return []any{id, ok}
		}

		assert.Equal(t, []any{int64(42), true}, chatId(newRequest(strings.NewReader(`{"chat_id":"42"}`))))
		assert.Equal(t, []any{int64(42), true}, chatId(newRequest(strings.NewReader(`{"chat_id":42}`))))
		// the username of a channel
		assert.Equal(t, []any{"@channel", true}, chatId(newRequest(strings.NewReader(`{"chat_id":"@channel"}`))))
		assert.Equal(t, []any{nil, false}, chatId(newRequest(strings.NewReader(`not json`))))
		assert.Equal(t, []any{nil, false}, chatId(newRequest(strings.NewReader(`{"text":"x"}`))))

		// streamed body (e.g. multipart upload) can not be read again
		pipeReader, pipeWriter := io.Pipe()
		defer pipeWriter.Close()
		assert.Equal(t, []any{nil, false}, chatId(newRequest(pipeReader)))

		request := newRequest(strings.NewReader(`{"chat_id":"42"}`))
		request.GetBody = func() (io.ReadCloser, error) {
			return nil, errors.New("body is not available")
		}
		assert.Equal(t, []any{nil, false}, chatId(request))
	})

	t.Run("redact", func(t *testing.T) {
		assert.Equal(t, "error 1:x", (&TelegramController{}).redact("error 1:x"))
		assert.Equal(t, "error 1:x", (&TelegramController{bot: &tele.Bot{}}).redact("error 1:x"))
		assert.Equal(t, "error <token>", (&TelegramController{bot: &tele.Bot{Token: "1:x"}}).redact("error 1:x"))
	})

	t.Run("rate_limiter_waiting_gauge", func(t *testing.T) {
		sendWaitingCount.Add(2)
		defer sendWaitingCount.Add(-2)

		assert.Equal(t, float64(2), RateLimiterWaitingGauge.Get())
	})
}
