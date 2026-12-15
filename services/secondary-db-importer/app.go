package main

import (
	"context"
	"database/sql"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/supervisor"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/kneu-messenger-pigeon/pigeon/services/secondary-db-importer/disciplines"
	"github.com/kneu-messenger-pigeon/pigeon/services/secondary-db-importer/lessons"
	"github.com/kneu-messenger-pigeon/pigeon/services/secondary-db-importer/scores"
	"github.com/kneu-messenger-pigeon/pigeon/services/secondary-db-importer/watcher"
	_ "github.com/nakagami/firebirdsql"
	"github.com/segmentio/kafka-go"
	"io"
	"log/slog"
	"os"
	"time"
)

const ExitCodeMainError = 1
const ExitCodeLoopIsBroken = 2
const ExitCodeTooManyErrorInLoop = 3

// dbConnMaxIdleTime is shorter than PAUSE_AFTER_SUCCESS, the pause of the watcher between its checks.
const dbConnMaxIdleTime = 5 * time.Minute

// runApp runs the former secondary-db-watcher and secondary-db-{disciplines,lessons,scores}-importer
// services as components of one process, until ctx is done or one of them stops. They log to out,
// from the level of LOG_LEVEL, each as its component.
func runApp(ctx context.Context, out io.Writer) error {
	envFilename := ""
	if _, err := os.Stat(".env"); err == nil {
		envFilename = ".env"
	}

	config, err := loadConfig(envFilename)
	if err != nil {
		return errors.New("Failed to load config: " + err.Error())
	}

	victoriametricsinit.InitMetrics("secondary-db-importer")

	db, err := sql.Open(config.dekanatDbDriverName, config.secondaryDekanatDbDSN)
	if err != nil {
		return errors.New("Wrong connection configuration for secondary Dekanat DB: " + err.Error())
	}
	defer db.Close()
	// A connection left open stays attached to the copy of the DB it was opened to, until the DB is
	// shut down (gfix -shut). Closing an idle one lets each check of the watcher, every
	// PAUSE_AFTER_SUCCESS (10 minutes), open a new connection, to the copy restored since.
	db.SetConnMaxIdleTime(dbConnMaxIdleTime)

	log := logging.New(out, config.logLevel)

	// kafka.Writer is safe for concurrent use: one writer of the meta events serves the watcher, lessons and scores
	metaEventsWriter := newWriter(config, events.MetaEventsTopic)
	defer metaEventsWriter.Close()

	watcherComponent, err := watcher.New(log.With("component", "watcher"), config.watcher, db, metaEventsWriter)
	if err != nil {
		return err
	}

	disciplinesWriter := newWriter(config, events.DisciplinesTopic)
	defer disciplinesWriter.Close()
	rawLessonsWriter := newWriter(config, events.RawLessonsTopic)
	defer rawLessonsWriter.Close()
	rawScoresWriter := newWriter(config, events.RawScoresTopic)
	defer rawScoresWriter.Close()

	// the readers are closed first (deferred last): they leave their consumer groups
	disciplinesReader := newMetaEventsReader(config, disciplines.ConsumerGroup)
	defer disciplinesReader.Close()
	lessonsReader := newMetaEventsReader(config, lessons.ConsumerGroup)
	defer lessonsReader.Close()
	scoresReader := newMetaEventsReader(config, scores.ConsumerGroup)
	defer scoresReader.Close()

	return supervisor.Run(ctx, log, []supervisor.Component{
		{Name: "watcher", Run: watcherComponent.Run},
		{Name: "disciplines", Run: func(ctx context.Context) error {
			return disciplines.Run(ctx, log.With("component", "disciplines"), db, disciplinesReader, disciplinesWriter)
		}},
		{Name: "lessons", Run: func(ctx context.Context) error {
			return lessons.Run(ctx, log.With("component", "lessons"), db, lessonsReader, rawLessonsWriter, metaEventsWriter)
		}},
		{Name: "scores", Run: func(ctx context.Context) error {
			return scores.Run(
				ctx, log.With("component", "scores"), db, scoresReader, rawScoresWriter, metaEventsWriter,
				config.workerPoolSize,
			)
		}},
	})
}

func newWriter(config Config, topic string) *kafka.Writer {
	return &kafka.Writer{
		Addr:        kafka.TCP(config.kafkaHost),
		Topic:       topic,
		Balancer:    &kafka.LeastBytes{},
		Compression: events.WriterCompression,
	}
}

// newMetaEventsReader makes the reader of the meta events of an importer, configured as the former services did.
func newMetaEventsReader(config Config, groupID string) *kafka.Reader {
	connection := kafkaconsumer.Connection{Host: config.kafkaHost, Timeout: config.kafkaTimeout, Attempts: config.kafkaAttempts}
	return kafkaconsumer.NewReader(connection, groupID, events.MetaEventsTopic)
}

// handleExitError logs the error that runApp returned, as a record of its own, and returns the exit code.
func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		logging.New(errStream, slog.LevelDebug).Error("service failed", "error", err)
	}

	if errors.Is(err, watcher.TooManyError) {
		return ExitCodeTooManyErrorInLoop
	}

	if errors.Is(err, watcher.BreakLoopError) {
		return ExitCodeLoopIsBroken
	}

	if err != nil {
		return ExitCodeMainError
	}

	return 0
}
