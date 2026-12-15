package logging

import (
	"log"
	"log/slog"
	"strings"
)

// NewErrorLog returns a *log.Logger for code that reports its errors through the log package, as the ErrorLog of
// an http.Server: it writes each message as an ERROR record of logger, with the constant msg and the message,
// without its final newline, as "error". A message of several lines, as a panic with its stack, is one record.
func NewErrorLog(logger *slog.Logger, msg string) *log.Logger {
	return log.New(errorLogWriter{logger: logger, msg: msg}, "", 0)
}

// errorLogWriter is the output of the logger of NewErrorLog, which writes each message with one call of Write.
type errorLogWriter struct {
	logger *slog.Logger
	msg    string
}

func (w errorLogWriter) Write(p []byte) (int, error) {
	w.logger.Error(w.msg, "error", strings.TrimSuffix(string(p), "\n"))
	return len(p), nil
}
