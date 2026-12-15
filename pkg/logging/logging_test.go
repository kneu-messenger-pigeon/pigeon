package logging

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNew(t *testing.T) {
	out := &bytes.Buffer{}
	logger := New(out).With("module", "test")

	logger.Debug("debug record", "count", 2)
	logger.Error("failed", "error", errors.New("connection refused"))

	lines := bytes.Split(bytes.TrimSuffix(out.Bytes(), []byte("\n")), []byte("\n"))
	assert.Len(t, lines, 2)

	var record struct {
		Time   time.Time
		Level  string
		Msg    string
		Module string
		Count  int
		Error  string
	}
	assert.NoError(t, json.Unmarshal(lines[0], &record))
	assert.WithinDuration(t, time.Now(), record.Time, time.Minute)
	assert.Equal(t, "DEBUG", record.Level)
	assert.Equal(t, "debug record", record.Msg)
	assert.Equal(t, "test", record.Module)
	assert.Equal(t, 2, record.Count)

	assert.NoError(t, json.Unmarshal(lines[1], &record))
	assert.Equal(t, "ERROR", record.Level)
	// an error is written as its text
	assert.Equal(t, "connection refused", record.Error)
}

func TestNewWithoutTime(t *testing.T) {
	out := &bytes.Buffer{}
	logger := NewWithoutTime(out)

	logger.Info("started", slog.Group("since", "time", "03:00"))

	// the time of the record is left out, not a time in a group
	assert.Equal(t, `{"level":"INFO","msg":"started","since":{"time":"03:00"}}`+"\n", out.String())
}

// writerWithLogger has a logger of its own, as the output of a component of the supervisor.
type writerWithLogger struct {
	io.Writer
	logger *slog.Logger
}

func (w writerWithLogger) Logger() *slog.Logger {
	return w.logger
}

func TestFromWriter(t *testing.T) {
	t.Run("the writer's own logger", func(t *testing.T) {
		own := NewWithoutTime(&bytes.Buffer{})
		assert.Same(t, own, FromWriter(writerWithLogger{Writer: &bytes.Buffer{}, logger: own}))
	})

	t.Run("a new logger of any other writer", func(t *testing.T) {
		out := &bytes.Buffer{}

		FromWriter(out).Warn("retry")

		assert.Contains(t, out.String(), `"level":"WARN","msg":"retry"}`+"\n")
	})
}
