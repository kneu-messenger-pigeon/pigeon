// Package logging makes the loggers of the services: log/slog records written as JSON lines, one record a line,
// to the output of the container.
//
// Loki parses such a line with no rule of Alloy: it takes detected_level from "level", and `| json` in a query
// gives the other fields, as {service="score-storage"} | json | consumer="*writer.ScoreWriter". The service is
// the label of the container already, so a record names the part of the service that logs it: "module" (a
// package of pkg/) and "component" (a part of the service).
//
// The levels:
//   - ERROR: an operation failed, and what it was to do is lost or left for later: a query, a send, a commit.
//   - WARN: something unexpected that the service handles: a retry, an input that it skips.
//   - INFO: the start and the end of the service and of its parts, and the summary of a piece of work.
//   - DEBUG: the steps of a piece of work, one record for each event or check.
//
// A record has a constant msg and its values as attributes: "error" for an error, ids as numbers.
package logging

import (
	"fmt"
	"io"
	"log/slog"
)

// New returns a logger that writes each record of level or above to w as a line of JSON: time, level, msg,
// then its attributes.
func New(w io.Writer, level slog.Leveler) *slog.Logger {
	return newLogger(w, level, nil)
}

// NewWithoutTime is New of all the levels with no time, for a test to compare whole lines.
func NewWithoutTime(w io.Writer) *slog.Logger {
	return newLogger(w, slog.LevelDebug, func(groups []string, attr slog.Attr) slog.Attr {
		if len(groups) == 0 && attr.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return attr
	})
}

func newLogger(w io.Writer, level slog.Leveler, replaceAttr func(groups []string, attr slog.Attr) slog.Attr) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: replaceAttr}))
}

// ParseLevel parses LOG_LEVEL, the lowest level of the records a service writes: debug, info, warn or error,
// in any case. An empty value is debug: a service that is not given a level writes all its records.
func ParseLevel(value string) (slog.Level, error) {
	if value == "" {
		return slog.LevelDebug, nil
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(value)); err != nil {
		return 0, fmt.Errorf("LOG_LEVEL %q: expected debug, info, warn or error", value)
	}
	return level, nil
}

// FromWriter returns the logger of code that is still given an io.Writer to log to: the writer's own logger,
// when it has a Logger method, else New(w) of all the levels. The output of a component of the supervisor has
// one: it starts its lines with the name of the component, which a JSON line must not start with.
func FromWriter(w io.Writer) *slog.Logger {
	if withLogger, ok := w.(interface{ Logger() *slog.Logger }); ok {
		return withLogger.Logger()
	}
	return New(w, slog.LevelDebug)
}
