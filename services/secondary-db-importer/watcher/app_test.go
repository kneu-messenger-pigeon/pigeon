package watcher

import (
	"bytes"
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
	"testing"
	"time"
)

func TestNew(t *testing.T) {
	t.Run("storage file is a directory", func(t *testing.T) {
		dir := t.TempDir()

		watcher, err := New(logging.NewWithoutTime(&bytes.Buffer{}), Config{StorageFile: dir}, nil, mocks.NewWriterInterface(t))

		assert.Nil(t, watcher)
		assert.ErrorContains(t, err, "Failed to load storage file "+dir+" - ")
	})

	t.Run("valid", func(t *testing.T) {
		var out bytes.Buffer
		config := Config{StorageFile: t.TempDir() + "/storage.json"}
		writer := mocks.NewWriterInterface(t)

		log := logging.NewWithoutTime(&out)
		watcher, err := New(log, config, nil, writer)

		assert.NoError(t, err)
		assert.Equal(t, config, watcher.config)
		assert.Equal(t, config.StorageFile, watcher.storage.File)
		assert.Same(t, log, watcher.log)
		assert.Same(t, log, watcher.eventbus.log)
		assert.Equal(t, writer, watcher.eventbus.writer)
	})
}

func TestRun(t *testing.T) {
	// no query is expected, so each check of the DB fails
	newWatcher := func(t *testing.T, out *bytes.Buffer, config Config) *Watcher {
		db, _, err := sqlmock.New()
		assert.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		config.StorageFile = t.TempDir() + "/storage.json"
		watcher, err := New(logging.NewWithoutTime(out), config, db, mocks.NewWriterInterface(t))
		assert.NoError(t, err)
		return watcher
	}

	t.Run("cancelled", func(t *testing.T) {
		var out bytes.Buffer
		watcher := newWatcher(t, &out, Config{PauseAfterSuccess: time.Hour, PauseAfterError: time.Hour, ErrorCountToBreak: 3})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := watcher.Run(ctx)

		assert.NoError(t, err)
		assert.Contains(t, out.String(), `{"level":"WARN","msg":"check failed, retry","failures":1,"retry_in":"1h0m0s","error":"Failed to get DB state: Failed to get last datetime from DB: `)
		assert.Contains(t, out.String(), `{"level":"INFO","msg":"stopped"}`+"\n")
	})

	t.Run("too many errors", func(t *testing.T) {
		var out bytes.Buffer
		watcher := newWatcher(t, &out, Config{PauseAfterSuccess: time.Hour, PauseAfterError: time.Hour, ErrorCountToBreak: 1})

		err := watcher.Run(context.Background())

		assert.ErrorIs(t, err, TooManyError)
		assert.Contains(t, out.String(), `{"level":"ERROR","msg":"too many failed checks in a row, stop","failures":1,"error":"Failed to get DB state: `)
		assert.NotContains(t, out.String(), `"level":"WARN"`)
	})
}
