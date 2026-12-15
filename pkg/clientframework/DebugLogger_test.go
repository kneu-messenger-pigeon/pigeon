package clientframework

import (
	"bytes"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
	"testing"
)

func TestDebugLogger_Debug(t *testing.T) {
	t.Run("enabled", func(t *testing.T) {
		out := &bytes.Buffer{}
		logger := NewDebugLogger(logging.NewWithoutTime(out), true)

		logger.Debug("test message", "lesson_id", 15)
		assert.Equal(t, `{"level":"DEBUG","msg":"test message","lesson_id":15}`+"\n", out.String())
	})

	t.Run("disabled", func(t *testing.T) {
		out := &bytes.Buffer{}
		logger := NewDebugLogger(logging.NewWithoutTime(out), false)

		logger.Debug("test message")
		assert.Empty(t, out.String())
	})

	t.Run("no logger", func(t *testing.T) {
		assert.NotPanics(t, func() {
			(&DebugLogger{enabled: true}).Debug("test message")
		})
	})

	t.Run("with logger", func(t *testing.T) {
		out := &bytes.Buffer{}
		partLog := logging.NewWithoutTime(out).With("component", "test")
		logger := &DebugLogger{log: logging.NewWithoutTime(&bytes.Buffer{}), enabled: true}

		logger.WithLogger(partLog).Debug("test message")
		assert.Equal(t, `{"level":"DEBUG","msg":"test message","component":"test"}`+"\n", out.String())

		out.Reset()
		(&DebugLogger{}).WithLogger(partLog).Debug("test message")
		assert.Empty(t, out.String(), "a disabled debug logger stays disabled")
	})
}
