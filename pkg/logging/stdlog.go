package logging

import (
	"context"
	"log"
	"log/slog"
	"strings"
)

// retriedAcceptPrefix starts the message of an http.Server whose accept failed with a temporary error, as a process
// out of file descriptors: "http: Accept error: <error>; retrying in <delay>". The server retries the accept itself.
const retriedAcceptPrefix = "http: Accept error: "

// NewErrorLog returns a *log.Logger for code that reports its errors through the log package, as the ErrorLog of
// an http.Server: it writes each message as an ERROR record of logger, with the constant msg and the message,
// without its final newline, as "error". A message of several lines, as a panic with its stack, is one record. A
// failed accept that the server retries, "http: Accept error: ...", is a WARN record instead: nothing is lost.
func NewErrorLog(logger *slog.Logger, msg string) *log.Logger {
	return log.New(errorLogWriter{logger: logger, msg: msg}, "", 0)
}

// errorLogWriter is the output of the logger of NewErrorLog, which writes each message with one call of Write.
type errorLogWriter struct {
	logger *slog.Logger
	msg    string
}

func (w errorLogWriter) Write(p []byte) (int, error) {
	message := strings.TrimSuffix(string(p), "\n")
	level := slog.LevelError
	if strings.HasPrefix(message, retriedAcceptPrefix) {
		level = slog.LevelWarn
	}
	w.logger.Log(context.Background(), level, w.msg, "error", message)
	return len(p), nil
}
