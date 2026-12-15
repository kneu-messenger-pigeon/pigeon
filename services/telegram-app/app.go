package main

import (
	"context"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/redis/go-redis/v9"
	tele "gopkg.in/telebot.v4"
	"io"
	"log/slog"
	"os"
	"time"
)

const ExitCodeMainError = 1

const clientName = "telegram-app"

// runApp runs the Telegram client until ctx is done, then stops it gracefully. It logs to out, from the level of
// LOG_LEVEL: the controller and the Telegram API calls (component "telegram api") here, the other parts in
// clientframework, and the lines of go-redis (module "go-redis").
func runApp(ctx context.Context, out io.Writer) error {
	envFilename := ""
	if _, err := os.Stat(".env"); err == nil {
		envFilename = ".env"
	}

	config, err := loadConfig(envFilename)
	if err != nil {
		return err
	}
	log := logging.New(out, config.LogLevel())
	// the lines that go-redis writes itself, as a failed dial; SetLogger is process-wide: one logger for all clients
	redis.SetLogger(logging.NewPrintfLogger(log, "go-redis"))
	controllerLog := log.With("component", "controller")

	pref := tele.Settings{
		Token:   config.telegramToken,
		Offline: config.telegramOffline,
		URL:     config.telegramURL,
		Poller: &tele.LongPoller{
			Timeout: time.Second * 30,
		},
		ParseMode: tele.ModeMarkdownV2,
		OnError:   newTelegramOnError(controllerLog, config.telegramToken),
		// logs failed and slow Telegram API calls, including getUpdates errors swallowed by the long poller
		Client: newTelegramHttpClient(log.With("component", "telegram api"), config.telegramToken),
	}

	bot, err := tele.NewBot(pref)
	if err != nil {
		return err
	}

	serviceContainer := clientframework.NewServiceContainer(config.BaseConfig, log)
	telegramController := NewTelegramController(serviceContainer, bot, controllerLog)
	serviceContainer.SetController(telegramController)

	serviceContainer.Executor.Execute(ctx)

	return nil
}

// handleExitError logs the error that runApp returned, as a record of its own, and returns the exit code.
func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		logging.New(errStream, slog.LevelDebug).Error("service failed", "error", err)
		return ExitCodeMainError
	}
	return 0
}

// newTelegramOnError returns the OnError of the bot. It logs the error that a handler returned, the failure of
// the update (traceMiddleware logs the update, with its stages, as DEBUG), or an error of telebot itself, with
// the token replaced.
func newTelegramOnError(log *slog.Logger, token string) func(err error, c tele.Context) {
	redactor := newTokenRedactor(token)
	return func(err error, c tele.Context) {
		if c != nil {
			studentId := uint32(0)
			if c.Get(contextStudentKey) != nil {
				studentId = getStudent(c).Id
			}

			log.Error(
				"update failed", "update_id", c.Update().ID, "student_id", studentId, "error", redactor.Replace(err.Error()),
			)
			OnUpdateErrorCount.Inc()
		} else {
			log.Error("telegram error", "error", redactor.Replace(err.Error()))
			OnErrorCount.Inc()
		}
	}
}
