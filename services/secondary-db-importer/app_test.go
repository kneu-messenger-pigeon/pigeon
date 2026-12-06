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
		assert.Regexp(t, regexp.MustCompile(`(?m)^\[watcher\] [0-9: -]+ Failed to get DB state: `), out.String())
		assert.Contains(t, out.String(), "[watcher] cancelled\n")
		assert.Equal(t, "secondary-db-importer", victoriametricsinit.LastInstance)
	})

	t.Run("an importer fails", func(t *testing.T) {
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

		var out bytes.Buffer
		err := runApp(context.Background(), &out)

		assert.Error(t, err)
		assert.Regexp(t, `^(disciplines|lessons|scores): .*failed to dial: failed to open connection to `+unreachableKafkaHost, err.Error())
		// the watcher, stopped by the failure of the importer, waited for its next check
		assert.Contains(t, out.String(), "[watcher] cancelled\n")
		assert.Equal(t, ExitCodeMainError, handleExitError(&bytes.Buffer{}, err))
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
	assert.Equal(t, 10000, config.MaxBytes)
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
			assert.Equal(t, testCase.err.Error()+"\n", out.String())
		}
	}
}
