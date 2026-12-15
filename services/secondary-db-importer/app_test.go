package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/kneu-messenger-pigeon/pigeon/services/secondary-db-importer/watcher"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// no Kafka listens there: dialing it fails at once
const unreachableKafkaHost = "127.0.0.1:1"

// useSqlmock makes runApp open a mock DB, which has no expected query: each check of the watcher fails.
func useSqlmock(t *testing.T) {
	dsn := "secondary-db-importer-" + t.Name()
	db, _, err := sqlmock.NewWithDSN(dsn)
	assert.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	t.Setenv("DEKANAT_DB_DRIVER_NAME", "sqlmock")
	t.Setenv("SECONDARY_DEKANAT_DB_DSN", dsn)
}

func TestRunApp(t *testing.T) {
	t.Run("cancelled, config from .env", func(t *testing.T) {
		unsetEnv(t, envNames...)
		useSqlmock(t)
		dir := t.TempDir()
		envFileContent := fmt.Sprintf(
			"KAFKA_HOST=%s\nSTORAGE_FILE=%s\nPAUSE_AFTER_ERROR=3600\n",
			unreachableKafkaHost, dir+"/storage.json",
		)
		assert.NoError(t, os.WriteFile(dir+"/.env", []byte(envFileContent), 0644))
		t.Chdir(dir)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var out bytes.Buffer
		err := runApp(ctx, &out)

		assert.NoError(t, err)
		assert.Regexp(t,
			`(?m)^\{"time":"[^"]+","level":"WARN","msg":"check failed, retry","component":"watcher","failures":1,`+
				`"retry_in":"1h0m0s","error":"Failed to get DB state: `,
			out.String(),
		)
		assert.Regexp(t, `(?m)^\{"time":"[^"]+","level":"INFO","msg":"stopped","component":"watcher"\}$`, out.String())
		assert.Equal(t, "secondary-db-importer", victoriametricsinit.LastInstance)
	})

	t.Run("Kafka is unreachable: the importers log it and fetch again", func(t *testing.T) {
		unsetEnv(t, envNames...)
		useSqlmock(t)
		setEnv(t, map[string]string{
			"KAFKA_HOST":           unreachableKafkaHost,
			"KAFKA_TIMEOUT":        "1",
			"KAFKA_ATTEMPTS":       "1",
			"STORAGE_FILE":         t.TempDir() + "/storage.json",
			"PAUSE_AFTER_ERROR":    "3600",
			"ERROR_COUNT_TO_BREAK": "100",
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// the run is stopped once each importer has logged a failed fetch
		out := &cancelOnOutput{cancel: cancel, awaited: []string{
			`"msg":"fetch failed","component":"disciplines",`,
			`"msg":"fetch failed","component":"lessons",`,
			`"msg":"fetch failed","component":"scores",`,
		}}
		err := runApp(ctx, out)

		assert.NoError(t, err)
		for _, component := range []string{"disciplines", "lessons", "scores"} {
			assert.Regexp(t,
				// a JSON line with no prefix: the component is its field
				`(?m)^\{"time":"[^"]+","level":"ERROR","msg":"fetch failed","component":"`+component+`",`+
					`"module":"kafkaconsumer","consumer":"`+component+`\.EventLoop",`+
					`"error":"[^"]*failed to dial: failed to open connection to `+regexp.QuoteMeta(unreachableKafkaHost),
				out.String(),
			)
		}
		assert.Regexp(t, `(?m)^\{"time":"[^"]+","level":"INFO","msg":"stopped","component":"watcher"\}$`, out.String())
	})
	t.Run("storage file is a directory", func(t *testing.T) {
		unsetEnv(t, envNames...)
		useSqlmock(t)
		storageDir := t.TempDir()
		t.Setenv("KAFKA_HOST", unreachableKafkaHost)
		t.Setenv("STORAGE_FILE", storageDir)

		var out bytes.Buffer
		err := runApp(context.Background(), &out)

		assert.ErrorContains(t, err, "Failed to load storage file "+storageDir+" - ")
		assert.Equal(t, ExitCodeMainError, handleExitError(&bytes.Buffer{}, err))
	})

	t.Run("wrong sql driver", func(t *testing.T) {
		unsetEnv(t, envNames...)
		t.Setenv("DEKANAT_DB_DRIVER_NAME", "dummy-not-exist")
		t.Setenv("SECONDARY_DEKANAT_DB_DSN", "dummy")
		t.Setenv("KAFKA_HOST", unreachableKafkaHost)

		var out bytes.Buffer
		err := runApp(context.Background(), &out)

		assert.EqualError(
			t, err,
			"Wrong connection configuration for secondary Dekanat DB: sql: unknown driver \"dummy-not-exist\" (forgotten import?)",
		)
	})

	t.Run("wrong env file", func(t *testing.T) {
		unsetEnv(t, envNames...)
		dir := t.TempDir()
		assert.NoError(t, os.Mkdir(dir+"/.env", 0755))
		t.Chdir(dir)

		var out bytes.Buffer
		err := runApp(context.Background(), &out)

		assert.ErrorContains(t, err, "Failed to load config: Error loading .env file: ")
	})
}

func TestNewWriter(t *testing.T) {
	writer := newWriter(Config{kafkaHost: "redpanda:9092"}, events.RawScoresTopic)
	defer writer.Close()

	assert.Equal(t, "redpanda:9092", writer.Addr.String())
	assert.Equal(t, events.RawScoresTopic, writer.Topic)
	assert.IsType(t, &kafka.LeastBytes{}, writer.Balancer)
	assert.Equal(t, events.WriterCompression, writer.Compression)
}

func TestNewMetaEventsReader(t *testing.T) {
	reader := newMetaEventsReader(
		Config{kafkaHost: unreachableKafkaHost, kafkaTimeout: time.Second * 7, kafkaAttempts: 2},
		"secondary-db-test-importer",
	)
	defer reader.Close()

	config := reader.Config()
	assert.Equal(t, []string{unreachableKafkaHost}, config.Brokers)
	assert.Equal(t, "secondary-db-test-importer", config.GroupID)
	assert.Equal(t, events.MetaEventsTopic, config.Topic)
	assert.Equal(t, 10, config.MinBytes)
	assert.Equal(t, 1000000, config.MaxBytes)
	assert.Equal(t, time.Second, config.MaxWait)
	assert.Equal(t, 2, config.MaxAttempts)
	assert.Equal(t, time.Second*7, config.Dialer.Timeout)
	assert.Equal(t, kafka.DefaultDialer.DualStack, config.Dialer.DualStack)
}

func TestHandleExitError(t *testing.T) {
	testCases := []struct {
		err          error
		expectedCode int
	}{
		{errors.New("dummy error"), ExitCodeMainError},
		{fmt.Errorf("watcher: %w", watcher.TooManyError), ExitCodeTooManyErrorInLoop},
		{fmt.Errorf("watcher: %w", watcher.BreakLoopError), ExitCodeLoopIsBroken},
		{nil, 0},
	}

	for _, testCase := range testCases {
		var out bytes.Buffer
		actualExitCode := handleExitError(&out, testCase.err)

		assert.Equal(t, testCase.expectedCode, actualExitCode, "handleExitError(%v)", testCase.err)
		if testCase.err == nil {
			assert.Empty(t, out.String())
		} else {
			assert.Regexp(t,
				`^\{"time":"[^"]+","level":"ERROR","msg":"service failed","error":"`+regexp.QuoteMeta(testCase.err.Error())+`"\}\n$`,
				out.String(),
			)
		}
	}
}

// cancelOnOutput keeps what is written to it, and calls cancel once it holds all the awaited texts.
type cancelOnOutput struct {
	mutex   sync.Mutex
	buffer  bytes.Buffer
	cancel  context.CancelFunc
	awaited []string
}

func (o *cancelOnOutput) Write(p []byte) (int, error) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	n, err := o.buffer.Write(p)
	var awaited []string
	for _, text := range o.awaited {
		if !strings.Contains(o.buffer.String(), text) {
			awaited = append(awaited, text)
		}
	}
	o.awaited = awaited
	if len(o.awaited) == 0 {
		o.cancel()
	}
	return n, err
}

func (o *cancelOnOutput) String() string {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	return o.buffer.String()
}
