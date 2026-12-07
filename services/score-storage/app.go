package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/supervisor"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/kneu-messenger-pigeon/pigeon/services/score-storage/api"
	"github.com/kneu-messenger-pigeon/pigeon/services/score-storage/writer"
	"github.com/redis/go-redis/v9"
	"io"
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

	logs := supervisor.NewOutput(out)
	apiOut := logs.Prefixed("api")
	if err = redisClient.Ping(ctx).Err(); err != nil {
		_, _ = fmt.Fprintf(apiOut, "Failed to connect to Redis: %s\n", err)
	}

	return supervisor.Run(ctx, logs.Prefixed("supervisor"), []supervisor.Component{
		{Name: "writer", Run: func(ctx context.Context) error {
			return writer.Run(ctx, logs.Prefixed("writer"), config.writer, redisClient)
		}},
		{Name: "api", Run: func(ctx context.Context) error {
			return api.Serve(ctx, apiOut, listener, redisClient)
		}},
	})
}

func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		_, _ = fmt.Fprintln(errStream, err)
		return ExitCodeMainError
	}

	return 0
}
