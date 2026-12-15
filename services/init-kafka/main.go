//go:build !test

package main

import (
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"log/slog"
	"os"
)

func main() {
	// no LOG_LEVEL: the few records of a run are all written
	os.Exit(handleExitError(os.Stderr, initKafka(logging.New(os.Stdout, slog.LevelDebug))))
}
