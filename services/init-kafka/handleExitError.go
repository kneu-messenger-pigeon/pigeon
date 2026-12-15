package main

import (
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"io"
	"log/slog"
)

const ExitCodeMainError = 1

// handleExitError logs the error that initKafka returned, as a record of its own, and returns the exit code.
func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		logging.New(errStream, slog.LevelDebug).Error("service failed", "error", err)
		return ExitCodeMainError
	}

	return 0
}
