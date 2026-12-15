// Package logging makes the loggers of the services: log/slog records written as JSON lines, one record a line,
// to the output of the container.
//
// Loki parses such a line with no rule of Alloy: it takes detected_level from "level", and `| json` in a query
// gives the other fields, as {service="score-storage"} | json | consumer="*writer.ScoreWriter". The service is
// the label of the container already, so a record names the part of the service that logs it: "module" (the
// package) and "component" (a component of the supervisor).
package logging

import (
	"io"
	"log/slog"
)

// New returns a logger that writes each record to w as a line of JSON: time, level, msg, then its attributes.
// It writes all the levels, DEBUG included: a record leaves no line out that a service printed before.
func New(w io.Writer) *slog.Logger {
	return newLogger(w, nil)
}

// NewWithoutTime is New with no time, for a test to compare whole lines.
func NewWithoutTime(w io.Writer) *slog.Logger {
	return newLogger(w, func(groups []string, attr slog.Attr) slog.Attr {
		if len(groups) == 0 && attr.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return attr
	})
}

func newLogger(w io.Writer, replaceAttr func(groups []string, attr slog.Attr) slog.Attr) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: replaceAttr}))
}

// FromWriter returns the logger of code that is still given an io.Writer to log to: the writer's own logger,
// when it has a Logger method, else New(w). The output of a component of the supervisor has one: it starts its
// lines with the name of the component, which a JSON line must not start with.
func FromWriter(w io.Writer) *slog.Logger {
	if withLogger, ok := w.(interface{ Logger() *slog.Logger }); ok {
		return withLogger.Logger()
	}
	return New(w)
}
