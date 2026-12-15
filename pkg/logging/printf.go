package logging

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
)

// PrintfLogger is the logger of a library that writes plain lines with Printf(ctx, format, args...), as
// go-redis does (redis.SetLogger takes it), with no import of the library here. It writes each line as a WARN
// record: the name of the library is its msg and its "module", the line its "text". WARN, as the library
// handles what it logs (a dial that it retries), or returns the failure to the caller, which logs it.
type PrintfLogger struct {
	log *slog.Logger
	msg string
}

// NewPrintfLogger returns the PrintfLogger of the library module, which writes to log.
func NewPrintfLogger(log *slog.Logger, module string) *PrintfLogger {
	return &PrintfLogger{log: log.With("module", module), msg: module}
}

// Printf writes the line of format and args, without a trailing newline, as a WARN record.
func (logger *PrintfLogger) Printf(ctx context.Context, format string, args ...any) {
	logger.log.WarnContext(ctx, logger.msg, "text", strings.TrimSuffix(fmt.Sprintf(format, args...), "\n"))
}
