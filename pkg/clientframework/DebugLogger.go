package clientframework

import (
	"log/slog"
)

// DebugLogger writes the DEBUG records of each step of a score change and of each received update. There are
// many of them, so it writes them only when DEBUG=true (BaseConfig.debug), and LOG_LEVEL is debug as well:
// production, which does not set DEBUG, writes none of them.
type DebugLogger struct {
	log     *slog.Logger
	enabled bool
}

// NewDebugLogger returns the debug logger that writes to log when it is enabled.
func NewDebugLogger(log *slog.Logger, enabled bool) *DebugLogger {
	return &DebugLogger{log: log, enabled: enabled}
}

// Debug writes a DEBUG record of msg and its attributes args, when the debug logger is enabled.
func (logger *DebugLogger) Debug(msg string, args ...any) {
	if !logger.enabled || logger.log == nil {
		return
	}

	logger.log.Debug(msg, args...)
}

// WithLogger returns the debug logger of a part of the client: it writes to log, the logger of the part, when
// this debug logger is enabled.
func (logger *DebugLogger) WithLogger(log *slog.Logger) *DebugLogger {
	return NewDebugLogger(log, logger.enabled)
}
