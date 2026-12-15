package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	tele "gopkg.in/telebot.v4"
)

const contextTraceKey = "trace"

// thresholds are variables to make them adjustable in tests
var (
	// an update which is handled longer is reported while it is still in progress (e.g. hung HTTP call)
	slowUpdateThreshold = 5 * time.Second
	// waiting for the send rate limiter longer than this is reported
	slowRateLimiterWait = time.Second
	// successful Telegram API calls (except long polling getUpdates) longer than this are reported
	slowTelegramApiCall = 5 * time.Second
	// repeated messages of the same kind (e.g. getUpdates errors in the poller loop) are logged once per interval
	diagnosticLogInterval = 30 * time.Second
)

type traceStage struct {
	name     string
	duration time.Duration
}

// updateTrace collects timings of the handling stages of one incoming update
// to log where the time was spent and why the user did not receive an answer.
type updateTrace struct {
	mutex sync.Mutex
	// attrs are the attributes of the update (updateAttrs) for its records
	attrs        []any
	start        time.Time
	currentStage string
	stages       []traceStage
	notes        []string
}

func newUpdateTrace(c tele.Context) *updateTrace {
	return &updateTrace{
		attrs: updateAttrs(c),
		start: time.Now(),
	}
}

func getTrace(c tele.Context) *updateTrace {
	if c == nil {
		return nil
	}
	trace, _ := c.Get(contextTraceKey).(*updateTrace)
	return trace
}

// begin starts the stage and returns the function which ends it and returns the stage duration. Nil-safe.
func (trace *updateTrace) begin(stage string) func() time.Duration {
	start := time.Now()
	if trace != nil {
		trace.mutex.Lock()
		trace.currentStage = stage
		trace.mutex.Unlock()
	}

	return func() time.Duration {
		duration := time.Since(start)
		trace.add(stage, duration)
		return duration
	}
}

// add records the finished stage. Nil-safe.
func (trace *updateTrace) add(stage string, duration time.Duration) {
	if trace == nil {
		return
	}
	trace.mutex.Lock()
	trace.stages = append(trace.stages, traceStage{name: stage, duration: duration})
	trace.currentStage = ""
	trace.mutex.Unlock()
}

// note adds the free form detail (e.g. disciplines count) to the trace. Nil-safe.
func (trace *updateTrace) note(format string, a ...any) {
	if trace == nil {
		return
	}
	trace.mutex.Lock()
	trace.notes = append(trace.notes, fmt.Sprintf(format, a...))
	trace.mutex.Unlock()
}

// recordArgs returns the attributes of a record of the update: those of the update, how long it has taken so far,
// its stages and notes, then args.
func (trace *updateTrace) recordArgs(args ...any) []any {
	record := append([]any{}, trace.attrs...)
	record = append(record, "took", formatDuration(time.Since(trace.start)), "trace", trace.summary())
	return append(record, args...)
}

func (trace *updateTrace) summary() string {
	trace.mutex.Lock()
	defer trace.mutex.Unlock()

	parts := make([]string, 0, len(trace.stages)+len(trace.notes)+1)
	for _, stage := range trace.stages {
		parts = append(parts, stage.name+"="+formatDuration(stage.duration))
	}
	if trace.currentStage != "" {
		parts = append(parts, "current_stage="+trace.currentStage)
	}
	parts = append(parts, trace.notes...)

	return strings.Join(parts, " ")
}

func formatDuration(duration time.Duration) string {
	if duration >= time.Millisecond {
		return duration.Round(time.Millisecond).String()
	}
	return duration.Round(time.Microsecond).String()
}

// updateAttrs returns the attributes of the update for its records: its id, what it is ("update") and its chat,
// without the user's free text (privacy).
func updateAttrs(c tele.Context) []any {
	update := c.Update()

	kind := "other"
	switch {
	case update.Callback != nil:
		data := update.Callback.Data
		if update.Callback.Unique != "" {
			data = update.Callback.Unique + "|" + data
		}
		kind = "callback " + strings.TrimPrefix(data, "\f")

	case update.Message != nil:
		kind = "message " + describeMessageText(update.Message.Text)
	}

	chatId := int64(0)
	if chat := c.Chat(); chat != nil {
		chatId = chat.ID
	} else if sender := c.Sender(); sender != nil {
		chatId = sender.ID
	}

	return []any{"update_id", update.ID, "update", kind, "chat_id", chatId}
}

func describeMessageText(text string) string {
	if text == "" {
		return "without text"
	}
	if strings.HasPrefix(text, "/") {
		return strings.Fields(text)[0]
	}
	return fmt.Sprintf("text(%d chars)", utf8.RuneCountInString(text))
}

// logThrottle limits repeated log messages of the same kind to one per interval.
type logThrottle struct {
	mutex    sync.Mutex
	interval time.Duration
	entries  map[string]*logThrottleEntry
}

type logThrottleEntry struct {
	lastLoggedAt time.Time
	suppressed   int
}

func newLogThrottle(interval time.Duration) *logThrottle {
	return &logThrottle{
		interval: interval,
		entries:  make(map[string]*logThrottleEntry),
	}
}

// allow reports whether the message of this kind should be logged now
// and how many messages of this kind were suppressed since the last logged one. Nil-safe: always allows.
func (throttle *logThrottle) allow(key string) (allowed bool, suppressed int) {
	if throttle == nil {
		return true, 0
	}

	throttle.mutex.Lock()
	defer throttle.mutex.Unlock()

	entry := throttle.entries[key]
	if entry == nil {
		entry = &logThrottleEntry{}
		throttle.entries[key] = entry
	}

	now := time.Now()
	if !entry.lastLoggedAt.IsZero() && now.Sub(entry.lastLoggedAt) < throttle.interval {
		entry.suppressed++
		return false, 0
	}

	suppressed = entry.suppressed
	entry.suppressed = 0
	entry.lastLoggedAt = now
	return true, suppressed
}

// appendSuppressed appends to the attributes of a record the number of the records of its kind that the throttle
// left out since the last one, when there are any.
func appendSuppressed(args []any, suppressed int) []any {
	if suppressed == 0 {
		return args
	}
	return append(args, "suppressed", suppressed)
}

// telegramApiLogger logs failed and slow Telegram Bot API calls, as WARN records: the caller handles the error
// (the poller retries, an action returns it).
// telebot swallows getUpdates errors of the long poller (they are passed to OnError only in verbose mode),
// so without it e.g. "Conflict: terminated by other getUpdates request" (another bot instance with the same token)
// or a webhook set for the bot are invisible: the bot just does not receive updates.
type telegramApiLogger struct {
	transport http.RoundTripper
	log       *slog.Logger
	redactor  *strings.Replacer
	throttle  *logThrottle
}

func newTelegramHttpClient(log *slog.Logger, token string) *http.Client {
	return &http.Client{
		// the same timeout as telebot sets for the default client
		Timeout:   time.Minute,
		Transport: newTelegramApiLogger(http.DefaultTransport, log, token),
	}
}

func newTelegramApiLogger(transport http.RoundTripper, log *slog.Logger, token string) *telegramApiLogger {
	return &telegramApiLogger{
		transport: transport,
		log:       log,
		redactor:  newTokenRedactor(token),
		throttle:  newLogThrottle(diagnosticLogInterval),
	}
}

func newTokenRedactor(token string) *strings.Replacer {
	if token == "" {
		return strings.NewReplacer()
	}
	return strings.NewReplacer(token, "<token>")
}

func (logger *telegramApiLogger) RoundTrip(request *http.Request) (*http.Response, error) {
	start := time.Now()
	response, err := logger.transport.RoundTrip(request)
	duration := time.Since(start)

	method := path.Base(request.URL.Path)

	if err != nil {
		// the bot is stopping: telebot cancels the pending requests
		if errors.Is(err, context.Canceled) {
			return response, err
		}

		telegramApiErrorCounter(method).Inc()
		logger.warn(request, duration, method+":transport", "telegram api call failed", "error", err.Error())
		return response, err
	}

	if response.StatusCode != http.StatusOK {
		body, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			telegramApiErrorCounter(method).Inc()
			logger.warn(
				request, duration, method+":read", "telegram api response not read",
				"status", response.StatusCode, "error", readErr.Error(),
			)
			return nil, readErr
		}
		response.Body = io.NopCloser(bytes.NewReader(body))

		telegramApiErrorCounter(method).Inc()
		logger.warn(
			request, duration, method+":"+strconv.Itoa(response.StatusCode), "telegram api error response",
			append([]any{"status", response.StatusCode}, telegramErrorAttrs(body)...)...,
		)

	} else if duration >= slowTelegramApiCall && method != "getUpdates" {
		logger.warn(request, duration, method+":slow", "telegram api slow response")
	}

	return response, nil
}

// warn writes a WARN record of the call, at most one per diagnosticLogInterval of the kind throttleKey: its
// method, its chat, args, and how long it took. The token is replaced in the string values (the error of the
// transport has the URL of the call).
func (logger *telegramApiLogger) warn(request *http.Request, duration time.Duration, throttleKey string, msg string, args ...any) {
	allowed, suppressed := logger.throttle.allow(throttleKey)
	if !allowed {
		return
	}

	record := []any{"method", path.Base(request.URL.Path)}
	if chatId, ok := requestChatId(request); ok {
		record = append(record, "chat_id", chatId)
	}
	record = append(record, args...)
	record = append(record, "took", formatDuration(duration))
	for i, value := range record {
		if text, isText := value.(string); isText {
			record[i] = logger.redactor.Replace(text)
		}
	}

	logger.log.Warn(msg, appendSuppressed(record, suppressed)...)
}

// telegramErrorAttrs returns the attributes of an error response of the Bot API: its description and the wait
// that it asks for, or the start of a body that is not such a response.
func telegramErrorAttrs(body []byte) []any {
	var response struct {
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}

	if err := json.Unmarshal(body, &response); err != nil || response.Description == "" {
		const maxBodyLength = 200
		if len(body) > maxBodyLength {
			body = body[:maxBodyLength]
		}
		return []any{"response", string(body)}
	}

	attrs := []any{"description", response.Description}
	if response.Parameters.RetryAfter != 0 {
		attrs = append(attrs, "retry_in", (time.Second * time.Duration(response.Parameters.RetryAfter)).String())
	}
	return attrs
}

// requestChatId returns the chat_id of the request (telebot sends a JSON payload), to correlate a failed call
// with a user: a number, or the text of a chat_id that is not one (the username of a channel).
func requestChatId(request *http.Request) (any, bool) {
	if request.GetBody == nil {
		return nil, false
	}

	body, err := request.GetBody()
	if err != nil {
		return nil, false
	}
	defer body.Close()

	var payload struct {
		ChatId json.RawMessage `json:"chat_id"`
	}
	if json.NewDecoder(body).Decode(&payload) != nil || len(payload.ChatId) == 0 {
		return nil, false
	}

	chatId := strings.Trim(string(payload.ChatId), `"`)
	if id, err := strconv.ParseInt(chatId, 10, 64); err == nil {
		return id, true
	}
	return chatId, true
}

// traceMiddleware logs every handled update with the result, duration and stage timings.
// If handling takes longer than slowUpdateThreshold, it is reported while still in progress
// (with the current stage), so the hung calls are visible too.
func (controller *TelegramController) traceMiddleware() tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			trace := newUpdateTrace(c)
			c.Set(contextTraceKey, trace)

			watchdog := time.AfterFunc(slowUpdateThreshold, func() {
				SlowUpdateCount.Inc()
				controller.log.Warn("update still in progress", trace.recordArgs()...)
			})

			err := next(c)
			watchdog.Stop()

			studentId := uint32(0)
			if student := getStudent(c); student != nil {
				studentId = student.Id
			}

			args := trace.recordArgs("student_id", studentId)
			if err != nil {
				// the ERROR of the failure is the record of newTelegramOnError
				args = append(args, "error", controller.redact(err.Error()))
			}
			controller.log.Debug("update handled", args...)

			return err
		}
	}
}

// inspectIncomingUpdate is the poller filter: it sees every update received from Telegram, even ones without a handler.
func (controller *TelegramController) inspectIncomingUpdate(update *tele.Update) bool {
	if update.Callback != nil && !controller.isKnownCallback(update.Callback.Data) {
		UnhandledCallbackCount.Inc()
		controller.log.Warn("callback without a handler, ignored", updateAttrs(controller.bot.NewContext(*update))...)
	} else if controller.debugLogger != nil {
		controller.debugLogger.Debug("update received", updateAttrs(controller.bot.NewContext(*update))...)
	}

	return true
}

func (controller *TelegramController) isKnownCallback(data string) bool {
	if !strings.HasPrefix(data, "\f") {
		return false
	}

	unique, _, _ := strings.Cut(data[1:], "|")
	return unique == controller.markups.disciplineButton.Unique || unique == controller.markups.listButton.Unique
}

// warnThrottled writes a WARN record of the kind key at most once per diagnosticLogInterval.
func (controller *TelegramController) warnThrottled(key string, msg string, args ...any) {
	allowed, suppressed := controller.logThrottle.allow(key)
	if allowed {
		controller.log.Warn(msg, appendSuppressed(args, suppressed)...)
	}
}

func (controller *TelegramController) redact(text string) string {
	if controller.bot == nil || controller.bot.Token == "" {
		return text
	}
	return strings.ReplaceAll(text, controller.bot.Token, "<token>")
}
