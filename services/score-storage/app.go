package main

import (
	"context"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/supervisor"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/kneu-messenger-pigeon/pigeon/services/score-storage/api"
	"github.com/kneu-messenger-pigeon/pigeon/services/score-storage/writer"
	"github.com/redis/go-redis/v9"
	"io"
	"log/slog"
	"net"
	"os"
)

const ExitCodeMainError = 1

// runApp runs the former storage-writer and score-storage-api services as components of one
// process, which share one Redis client, until ctx is done or one of them stops.
func runApp(ctx context.Context, out io.Writer) error {
	envFilename := ""
	if _, err := os.Stat(".env"); err == nil {
		envFilename = ".env"
	}

	config, err := loadConfig(envFilename)
	if err != nil {
		return errors.New("Failed to load config: " + err.Error())
	}

	redisOptions, err := redis.ParseURL(config.redisDsn)
	if err != nil {
		return err
	}

	// listen before anything starts: a wrong LISTEN fails at once, before the writer joins its consumer group
	listener, err := net.Listen("tcp", config.listenAddress)
	if err != nil {
		return err
	}
	defer listener.Close()

	victoriametricsinit.InitMetrics("score-storage")

	redisClient := redis.NewClient(redisOptions)
	defer redisClient.Close()

	log := logging.New(out, config.logLevel)
	// the lines that go-redis writes itself, as a failed dial; SetLogger is process-wide: one logger for all clients
	redis.SetLogger(logging.NewPrintfLogger(log, "go-redis"))
	// the writer fails at its start without Redis; the API answers each request with the error
	if err = redisClient.Ping(ctx).Err(); err != nil {
		log.Warn("redis ping failed", "error", err)
	}

	return supervisor.Run(ctx, log, []supervisor.Component{
		{Name: "writer", Run: func(ctx context.Context) error {
			return writer.Run(ctx, log.With("component", "writer"), config.writer, redisClient)
		}},
		{Name: "api", Run: func(ctx context.Context) error {
			return api.Serve(ctx, log.With("component", "api"), listener, redisClient)
		}},
	})
}

// handleExitError logs the error that runApp returned, as a record of its own, and returns the exit code.
func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		logging.New(errStream, slog.LevelDebug).Error("service failed", "error", err)
		return ExitCodeMainError
	}

	return 0
}
