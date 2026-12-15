package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/authorizerclient"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreclient"
	"golang.org/x/time/rate"
	tele "gopkg.in/telebot.v4"
)

const startCommand = "/start"

const listCommand = "/list"

const resetCommand = "/reset"

// TelegramControllerStartedMessage is the msg of the record of the start of the bot.
const TelegramControllerStartedMessage = "controller started"

const sendRetryCount = 5

// sendRateLimit is the max number of messages per second the bot sends (replies and notifications together):
// Telegram allows bots about 30 messages per second, see https://core.telegram.org/bots/faq#my-bot-is-hitting-limits-how-do-i-avoid-this
const sendRateLimit = 30

const SupportInfo = "Підтримка та ідеї: @KneuJournalSupportBot"

// TelegramController is the Telegram bot. It logs to log, the logger of the component "controller": the start
// and the stop of the bot (INFO), each handled update (DEBUG), and a slow update, an ignored callback, a reply
// that anonymousReplyLimiter skips, a long wait to send and the details of a failed action (WARN): the failure
// itself is the ERROR of the update (newTelegramOnError) or of clientframework. debugLogger writes each received
// update and each step of a score message, when DEBUG=true.
type TelegramController struct {
	log                            *slog.Logger
	debugLogger                    *clientframework.DebugLogger
	bot                            *tele.Bot
	composer                       clientframework.MessageComposerInterface
	userRepository                 clientframework.UserRepositoryInterface
	userLogoutHandler              clientframework.UserLogoutHandlerInterface
	authorizerClient               authorizerclient.ClientInterface
	authorizationConfirmer         clientframework.UserAuthorizationConfirmerInterface
	scoreClient                    scoreclient.ClientInterface
	welcomeAnonymousDelayedDeleter contracts.DeleterInterface

	rateLimiter      *rate.Limiter
	anonymousReplies *anonymousReplyLimiter
	authRedirectUrl  string

	logThrottle *logThrottle

	markups struct {
		disciplineButton           *tele.InlineButton
		listButton                 *tele.InlineButton
		disciplineScoreReplyMarkup *tele.ReplyMarkup
		authorizedUserReplyMarkup  *tele.ReplyMarkup
		logoutUserReplyMarkup      *tele.ReplyMarkup
	}
}

func NewTelegramController(serviceContainer *clientframework.ServiceContainer, bot *tele.Bot, log *slog.Logger) *TelegramController {
	return &TelegramController{
		log:                            log,
		debugLogger:                    serviceContainer.DebugLogger.WithLogger(log),
		bot:                            bot,
		composer:                       clientframework.NewMessageComposer(clientframework.MessageComposerConfig{}),
		userRepository:                 serviceContainer.UserRepository,
		userLogoutHandler:              serviceContainer.UserLogoutHandler,
		authorizerClient:               serviceContainer.AuthorizerClient,
		authorizationConfirmer:         serviceContainer.UserAuthorizationConfirmer,
		scoreClient:                    serviceContainer.ScoreClient,
		welcomeAnonymousDelayedDeleter: serviceContainer.WelcomeAnonymousDelayedDeleter,
		rateLimiter:                    newSendRateLimiter(),
	}
}

func (controller *TelegramController) Init() {
	controller.composer.SetPostFilter(escapeMarkDown)
	controller.composer.SetValueEscaper(escapeMarkDownValue)
	controller.authRedirectUrl = fmt.Sprintf("https://t.me/%s?start", controller.bot.Me.Username)
	controller.logThrottle = newLogThrottle(diagnosticLogInterval)
	controller.anonymousReplies = newAnonymousReplyLimiter()

	controller.markups.disciplineButton = &tele.InlineButton{
		Unique: "discipline",
	}
	controller.markups.listButton = &tele.InlineButton{
		Text:   "Назад",
		Unique: "list",
	}

	controller.markups.disciplineScoreReplyMarkup = &tele.ReplyMarkup{
		OneTimeKeyboard: true,
		InlineKeyboard: [][]tele.InlineButton{
			{*controller.markups.listButton},
		},
	}

	controller.markups.authorizedUserReplyMarkup = &tele.ReplyMarkup{
		ResizeKeyboard: true,
		ReplyKeyboard: [][]tele.ReplyButton{
			{
				{Text: listCommand + " Мої результати"},
			},
		},
	}

	controller.markups.logoutUserReplyMarkup = &tele.ReplyMarkup{
		ResizeKeyboard: true,
		ReplyKeyboard: [][]tele.ReplyButton{
			{
				{Text: startCommand + " Запустити!"},
			},
		},
	}

	controller.setupRoutes()
}

func (controller *TelegramController) Execute(ctx context.Context, wg *sync.WaitGroup) {
	controller.Init()

	// log every received update in debug mode and callbacks without handler (they are silently ignored by telebot)
	controller.bot.Poller = tele.NewMiddlewarePoller(controller.bot.Poller, controller.inspectIncomingUpdate)

	go controller.bot.Start()
	controller.log.Info(TelegramControllerStartedMessage)
	<-ctx.Done()
	controller.bot.Stop()
	controller.log.Info("controller stopped")
	wg.Done()
}

func (controller *TelegramController) setupRoutes() {
	controller.bot.Use(controller.traceMiddleware())
	controller.bot.Use(onlyPrivateChatMiddleware())
	controller.bot.Use(confirmLoginMiddleware(controller.ConfirmLoginAction))
	controller.bot.Use(authMiddleware(controller.userRepository))
	controller.bot.Use(onlyAuthorizedMiddleware(controller.limitAnonymousReplies(controller.WelcomeAnonymousAction)))

	controller.bot.Handle(resetCommand, controller.ResetAction)
	controller.bot.Handle(startCommand, controller.DisciplinesListAction)
	controller.bot.Handle(listCommand, controller.DisciplinesListAction)
	controller.bot.Handle(controller.markups.listButton, controller.DisciplinesListAction)
	controller.bot.Handle(controller.markups.disciplineButton, controller.DisciplineScoresAction)
	controller.bot.Handle(tele.OnText, controller.DisciplinesListAction)
}

func (controller *TelegramController) ResetAction(c tele.Context) error {
	trace := getTrace(c)
	trace.note("action=ResetAction")
	defer trace.begin("logout")()

	return controller.userLogoutHandler.Handle(strconv.FormatInt(c.Chat().ID, 10))
}

func (controller *TelegramController) WelcomeAnonymousAction(c tele.Context) error {
	trace := getTrace(c)
	trace.note("action=WelcomeAnonymousAction")

	endStage := trace.begin("authorizer_api")
	authUrl, expireAt, err := controller.authorizerClient.GetAuthUrl(
		strconv.FormatInt(c.Chat().ID, 10),
		controller.authRedirectUrl,
	)
	endStage()

	if err != nil {
		controller.log.Warn("auth url request failed", "error", err)
		return err
	}

	err, messageText := controller.composer.ComposeWelcomeAnonymousMessage(
		models.WelcomeAnonymousMessageData{
			AuthUrl:  authUrl,
			ExpireAt: expireAt,
		},
	)
	if err != nil {
		return err
	}

	var message *tele.Message
	message, err = controller.send(trace, c.Recipient(), messageText, tele.Protected, controller.markups.logoutUserReplyMarkup)

	if err != nil {
		return err
	}

	controller.welcomeAnonymousDelayedDeleter.AddToQueue(&contracts.DeleteTask{
		ScheduledAt: expireAt.Unix(),
		MessageId:   int32(message.ID),
		ChatId:      c.Chat().ID,
	})

	return nil
}

// ConfirmLoginAction handles the "/start <confirmation code>" that the deep link of the authorizer sends
// after a login at KNEU: the student is bound only if the code comes from the chat that asked for the login.
func (controller *TelegramController) ConfirmLoginAction(c tele.Context) error {
	trace := getTrace(c)
	trace.note("action=ConfirmLoginAction")

	endStage := trace.begin("confirm_login")
	result, err := controller.authorizationConfirmer.Confirm(strconv.FormatInt(c.Chat().ID, 10), c.Message().Payload)
	endStage()
	trace.note("login_confirm_result=%d", result)

	if err != nil || result == models.LoginConfirmed {
		// on success the welcome message is sent by WelcomeAuthorizedAction
		return err
	}

	// a code that confirms nothing: a chat can send any number of them
	if !controller.allowAnonymousReply(c) {
		return nil
	}

	var message string
	if result == models.LoginOfOtherChat {
		err, message = controller.composer.ComposeLoginOfOtherChatMessage()
	} else {
		err, message = controller.composer.ComposeLoginNotFoundMessage()
	}

	if err == nil {
		_, err = controller.send(trace, c.Recipient(), message)
	}

	return err
}

// limitAnonymousReplies runs the handler of a chat that is not logged in only within anonymousReplyLimiter.
func (controller *TelegramController) limitAnonymousReplies(handler tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		if !controller.allowAnonymousReply(c) {
			return nil
		}
		return handler(c)
	}
}

// allowAnonymousReply tells whether the bot may reply to the chat of the update, which is not logged in (see
// anonymousReplyLimiter). A refused reply is counted, noted in the trace of the update, and logged now and then.
func (controller *TelegramController) allowAnonymousReply(c tele.Context) bool {
	limit := controller.anonymousReplies.Allow(c.Chat().ID, time.Now())
	if limit == anonymousLimitNone {
		return true
	}

	anonymousRepliesSkippedCount(limit).Inc()
	getTrace(c).note("anonymous_reply_skipped=%s", limit)
	controller.warnThrottled("anonymous_flood", "anonymous reply skipped", "limit", string(limit))
	return false
}

func (controller *TelegramController) HandleDeleteTask(task *contracts.DeleteTask) error {
	err := controller.bot.Delete(tele.StoredMessage{
		MessageID: strconv.Itoa(int(task.GetMessageId())),
		ChatID:    task.GetChatId(),
	})
	if isBlockedByUserErr(err) {
		// a chat that blocked the bot or is gone: nothing can be deleted there, which is no failure
		return nil
	}
	return err
}

func (controller *TelegramController) WelcomeAuthorizedAction(event *events.UserAuthorizedEvent) error {
	student := controller.userRepository.GetStudent(event.ClientUserId)

	err, message := controller.composer.ComposeWelcomeAuthorizedMessage(
		models.UserAuthorizedMessageData{
			StudentMessageData: models.NewStudentMessageData(student),
		},
	)
	if err == nil {
		_, err = controller.send(
			nil,
			makeChatId(event.ClientUserId),
			message,
			controller.markups.authorizedUserReplyMarkup,
		)

		if isBlockedByUserErr(err) {
			// the chat blocked the bot right after its login: nothing can be told to it, which is no failure
			return nil
		}
		if err != nil {
			controller.log.Warn("welcome message send failed", "error", err, "text", maskMessageText(message))
		}
	}

	return err
}

func (controller *TelegramController) LogoutFinishedAction(event *events.UserAuthorizedEvent) error {
	err, message := controller.composer.ComposeLogoutFinishedMessage()
	if err == nil {
		_, err = controller.send(nil, makeChatId(event.ClientUserId), message, controller.markups.logoutUserReplyMarkup)

		if isBlockedByUserErr(err) {
			// handleTelegramError logs out the chat that blocked the bot: nothing can be told to it, which is
			// no failure
			return nil
		}
		if err != nil {
			controller.log.Warn("logout message send failed", "error", err, "text", maskMessageText(message))
		}

	}
	return err
}

func (controller *TelegramController) DisciplinesListAction(c tele.Context) error {
	DisciplinesListActionRequestTotal.Inc()

	trace := getTrace(c)
	trace.note("action=DisciplinesListAction")

	student := getStudent(c)

	endStage := trace.begin("score_api")
	disciplines, err := controller.scoreClient.GetStudentDisciplines(student.Id)
	endStage()

	if err == nil {
		trace.note("disciplines=%d", len(disciplines))

		replyMarkup := &tele.ReplyMarkup{
			OneTimeKeyboard: true,
			InlineKeyboard:  make([][]tele.InlineButton, len(disciplines)),
		}

		var disciplineButton *tele.InlineButton

		for i, discipline := range disciplines {
			disciplineButton = controller.markups.disciplineButton.With(strconv.Itoa(discipline.Discipline.Id))
			disciplineButton.Text = discipline.Discipline.Name

			replyMarkup.InlineKeyboard[i] = []tele.InlineButton{
				*disciplineButton,
			}
		}

		var message string
		endStage = trace.begin("compose")
		err, message = controller.composer.ComposeDisciplinesListMessage(
			models.DisciplinesListMessageData{
				StudentMessageData: models.NewStudentMessageData(student),
				Disciplines:        disciplines,
				SupportInfo:        SupportInfo,
			},
		)
		endStage()

		if err == nil {
			trace.note("text_length=%d", utf8.RuneCountInString(message))
			_, err = controller.send(trace, c.Recipient(), message, replyMarkup)
		}
	}

	return err
}

func (controller *TelegramController) DisciplineScoresAction(c tele.Context) error {
	DisciplineScoresActionRequestTotal.Inc()

	trace := getTrace(c)
	trace.note("action=DisciplineScoresAction")

	var message string
	student := getStudent(c)
	disciplineId, _ := strconv.Atoi(c.Callback().Data)

	endStage := trace.begin("score_api")
	discipline, err := controller.scoreClient.GetStudentDiscipline(student.Id, disciplineId)
	endStage()

	if err != nil {
		// the user receives no answer: only buttons of the message are removed
		trace.note("reply_markup_removed")
		endStage = trace.begin("remove_reply_markup")
		controller.removeReplyMarkup(c.Message())
		endStage()
	} else {
		endStage = trace.begin("compose")
		err, message = controller.composer.ComposeDisciplineScoresMessage(
			models.DisciplinesScoresMessageData{
				StudentMessageData: models.NewStudentMessageData(student),
				Discipline:         discipline,
			},
		)
		endStage()

		if err == nil {
			trace.note("text_length=%d", utf8.RuneCountInString(message))
			_, err = controller.send(trace, c.Recipient(), message, controller.markups.disciplineScoreReplyMarkup)
		}
	}

	if err != nil && strings.Contains(err.Error(), "Bad Request: can't parse entities") {
		controller.log.Warn("discipline scores send failed", "error", err, "text", maskMessageText(message))
	}

	return err
}

func (controller *TelegramController) ScoreChangedAction(
	chatId string, previousMessageId string,
	disciplineScore *scoreapi.DisciplineScore, previousScore *scoreapi.Score,
) (err error, messageId string) {
	messageData := models.ScoreChangedMessageData{
		Discipline: disciplineScore.Discipline,
		Score:      disciplineScore.Score,
		Previous:   *previousScore,
	}

	err, messageText := controller.composer.ComposeScoreChanged(messageData)
	if err == nil {
		disciplineButton := controller.markups.disciplineButton.With(strconv.Itoa(disciplineScore.Discipline.Id))
		disciplineButton.Text = disciplineScore.Discipline.Name

		replyMarkup := &tele.ReplyMarkup{
			OneTimeKeyboard: true,
			InlineKeyboard: [][]tele.InlineButton{
				{
					*disciplineButton,
				},
			},
		}

		chatIdInt64 := makeInt64(chatId)
		var message *tele.Message
		if disciplineScore.Score.IsEqual(previousScore) {
			if previousMessageId != "" {
				err = controller.bot.Delete(tele.StoredMessage{
					MessageID: previousMessageId,
					ChatID:    chatIdInt64,
				})
				controller.debugScoreMessage("score message deleted", chatIdInt64, previousMessageId, err)
			}

		} else if previousMessageId == "" {
			message, err = controller.send(nil, tele.ChatID(chatIdInt64), messageText, replyMarkup)
			controller.debugScoreMessage("score message sent", chatIdInt64, describeMessageId(message), err)

		} else {
			message, err = controller.bot.Edit(tele.StoredMessage{
				MessageID: previousMessageId,
				ChatID:    chatIdInt64,
			}, messageText, replyMarkup)

			if errors.Is(err, tele.ErrSameMessageContent) || errors.Is(err, tele.ErrMessageNotModified) {
				controller.log.Debug("score message not modified, ignored")
				return nil, previousMessageId
			}
			controller.debugScoreMessage("score message edited", chatIdInt64, previousMessageId, err)
		}

		err = controller.handleTelegramError(err, chatIdInt64)

		if message != nil {
			return err, strconv.Itoa(message.ID)
		}
	}

	return err, ""
}

// debugScoreMessage writes the DEBUG record of a step of ScoreChangedAction that succeeded, to the debug logger:
// a failure is logged by clientframework, which gets the error.
func (controller *TelegramController) debugScoreMessage(msg string, chatId int64, messageId string, err error) {
	if err == nil {
		controller.debugLogger.Debug(msg, "chat_id", chatId, "message_id", messageId)
	}
}

// send sends the message with the rate limit and retries on "Too Many Requests" errors.
// trace is the trace of the update being handled; nil for messages not related to an update (e.g. notifications).
func (controller *TelegramController) send(trace *updateTrace, to tele.Recipient, what interface{}, opts ...interface{}) (message *tele.Message, err error) {
	floodError := &tele.FloodError{}

	for i := 0; i < sendRetryCount; i++ {
		err = controller.waitRateLimiter(trace)
		if err != nil {
			RateLimitErrorCount.Inc()
			return nil, err
		}

		endStage := trace.begin("telegram_send")
		message, err = controller.bot.Send(to, what, opts...)
		endStage()

		if errors.As(err, floodError) {
			TooManyRequestsCount.Inc()
			controller.warnThrottled(
				"flood", "too many requests, retry",
				"retry_in", (time.Second * time.Duration(floodError.RetryAfter)).String(),
				"attempt", i+1, "attempts", sendRetryCount,
			)
			endStage = trace.begin("flood_wait")
			time.Sleep(time.Second * time.Duration(floodError.RetryAfter))
			endStage()
			continue
		}

		return message, err
	}

	return nil, err
}

// newSendRateLimiter limits sending to sendRateLimit messages per second.
// Burst 1 spreads messages evenly, so no more than sendRateLimit messages are sent within any second.
func newSendRateLimiter() *rate.Limiter {
	return rate.NewLimiter(sendRateLimit, 1)
}

// waitRateLimiter waits for the send rate limiter. The limiter is shared by replies to users and score change
// notifications, so a big batch of notifications delays replies: long waits are reported to make it visible.
func (controller *TelegramController) waitRateLimiter(trace *updateTrace) error {
	endStage := trace.begin("rate_limit_wait")
	sendWaitingCount.Add(1)
	err := controller.rateLimiter.Wait(context.Background())
	stillWaiting := sendWaitingCount.Add(-1)
	waited := endStage()

	if waited >= slowRateLimiterWait {
		controller.warnThrottled(
			"rate_limiter", "send waited for the rate limiter", "took", formatDuration(waited), "waiting", stillWaiting,
		)
	}

	return err
}

func (controller *TelegramController) handleTelegramError(err error, chatId int64) error {
	if isBlockedByUserErr(err) {
		controller.debugLogger.Debug("chat blocked the bot, logout", "chat_id", chatId)
		// rewrite error to result of userLogoutHandler.Handle
		return controller.userLogoutHandler.Handle(strconv.FormatInt(chatId, 10))
	}

	return err
}

func (controller *TelegramController) removeReplyMarkup(message tele.Editable) {
	if message != nil {
		_, err := controller.bot.EditReplyMarkup(message, nil)
		if err != nil {
			controller.log.Warn("reply markup not removed", "error", err)
		}
	}
}
