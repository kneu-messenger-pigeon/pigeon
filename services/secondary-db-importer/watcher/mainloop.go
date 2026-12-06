package watcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

var BreakLoopError = errors.New("break loop")
var TooManyError = errors.New("too many error")

// runMainLoop runs the iterations, pausing between them, until ctx is done (checked during the pauses).
func runMainLoop(ctx context.Context, config Config, out io.Writer, iterationExecutor func() error) error {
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
			fmt.Fprintln(out, getCurrentDatetime()+" "+err.Error())

			errorCount++
			if errorCount >= config.ErrorCountToBreak {
				fmt.Fprintln(out, "Too many mistakes: "+err.Error())
				err = TooManyError
				break
			}

		} else {
			fmt.Fprintln(out, getCurrentDatetime()+" iteration done success")
			errorCount = 0
		}

		select {
		case <-time.After(pause): // nothing
		case <-ctx.Done():
			fmt.Fprintln(out, "cancelled")
			return nil
		}

	}

	return err
}

func getCurrentDatetime() string {
	return time.Now().Format("2006-01-02 15:04:05")
}
