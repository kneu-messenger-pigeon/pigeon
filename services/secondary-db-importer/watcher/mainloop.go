package watcher

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

var BreakLoopError = errors.New("break loop")
var TooManyError = errors.New("too many error")

// runMainLoop runs the iterations, pausing between them, until ctx is done (checked during the pauses).
// A failed iteration is a WARN record, until ErrorCountToBreak of them in a row stop the loop (ERROR).
func runMainLoop(ctx context.Context, config Config, log *slog.Logger, iterationExecutor func() error) error {
	var err error
	errorCount := 0
	var pause time.Duration
	for {
		err = iterationExecutor()

		if errors.Is(err, BreakLoopError) {
			break
		}

		pause = config.PauseAfterSuccess
		if err != nil {
			pause = config.PauseAfterError
			errorCount++
			if errorCount >= config.ErrorCountToBreak {
				log.Error("too many failed checks in a row, stop", "failures", errorCount, "error", err)
				err = TooManyError
				break
			}
			log.Warn("check failed, retry", "failures", errorCount, "retry_in", pause.String(), "error", err)

		} else {
			log.Debug("check done", "next_in", pause.String())
			errorCount = 0
		}

		select {
		case <-time.After(pause): // nothing
		case <-ctx.Done():
			log.Info("stopped")
			return nil
		}

	}

	return err
}
