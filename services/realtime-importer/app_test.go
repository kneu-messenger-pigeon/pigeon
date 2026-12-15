package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"log/slog"
	"os"
	"strconv"
	"testing"
)

func TestRunApp(t *testing.T) {
	t.Run("Run with mock config", func(t *testing.T) {
		_ = os.Setenv("KAFKA_HOST", expectedConfig.kafkaHost)
		_ = os.Setenv("DEKANAT_DB_DRIVER_NAME", "sqlite3")
		_ = os.Setenv("PRIMARY_DEKANAT_DB_DSN", os.TempDir()+"/test-sqlite.db")
		_ = os.Setenv("KAFKA_TIMEOUT", strconv.Itoa(int(expectedConfig.kafkaTimeout.Seconds())))
		_ = os.Setenv("AWS_SQS_QUEUE_URL", expectedConfig.sqsQueueUrl)
		_ = os.Setenv("STORAGE_DIR", expectedConfig.storageDir)
		_ = os.Setenv("PRIMARY_DEKANAT_PING_ATTEMPTS", "0")
		_ = os.Setenv("AWS_SQS_QUEUE_URL", "")

		// The event loop fetches SQS messages until it is stopped. Keep that away from real AWS and from
		// the developer's ~/.aws (profiles, credential_process): static dummy credentials and an endpoint
		// nothing listens on, so every receive fails locally.
		awsConfigDir := t.TempDir()
		t.Setenv("AWS_CONFIG_FILE", awsConfigDir+"/config")
		t.Setenv("AWS_SHARED_CREDENTIALS_FILE", awsConfigDir+"/credentials")
		t.Setenv("AWS_PROFILE", "")
		t.Setenv("AWS_DEFAULT_PROFILE", "")
		t.Setenv("AWS_ACCESS_KEY_ID", "test")
		t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
		t.Setenv("AWS_SESSION_TOKEN", "")
		t.Setenv("AWS_REGION", "eu-central-1")
		t.Setenv("AWS_ENDPOINT_URL", "http://127.0.0.1:1")

		// the importers write to out from their own goroutines
		var out syncBuffer
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		appDone := make(chan struct{})
		go func() {
			// stop after the first polls of the importers (this also guarantees the output asserted below)
			out.waitFor(`"msg":"checking score changes"`, 1, appDone)
			out.waitFor(`"msg":"checking created lessons"`, 1, appDone)
			cancel()
		}()

		err := runApp(ctx, &out)
		close(appDone)
		assert.NoError(t, err)

		outputString := out.String()

		// JSON lines of all the levels: no LOG_LEVEL is set
		assert.Regexp(t, `(?m)^\{"time":"[^"]+","level":"INFO","msg":"connected to the primary Dekanat DB","took":"[^"]+"\}$`, outputString)
		assert.Contains(t, outputString, `"level":"DEBUG","msg":"checking score changes","component":"updated scores importer",`)
		assert.NotContains(t, outputString, `"msg":"max lesson id taken from the DB"`)
		assert.Contains(t, outputString, `"level":"ERROR","msg":"max lesson id read failed","component":"created lessons importer","error":"near`)
		assert.Contains(t, outputString, `"level":"DEBUG","msg":"checking created lessons","component":"created lessons importer",`)

		assert.Equal(t, "realtime-importer", victoriametricsinit.LastInstance)
	})

	t.Run("Run with wrong env file", func(t *testing.T) {
		previousWd, err := os.Getwd()
		assert.NoErrorf(t, err, "Failed to get working dir: %s", err)
		tmpDir := t.TempDir()
		tmpEnvFilepath := tmpDir + "/.env"

		defer func() {
			_ = os.Chdir(previousWd)
			_ = os.Remove(tmpEnvFilepath)
			_ = os.Remove(tmpDir)
		}()

		if _, err := os.Stat(tmpDir); errors.Is(err, os.ErrNotExist) {
			err := os.Mkdir(tmpDir, os.ModePerm)
			assert.NoErrorf(t, err, "Failed to create tmp dir %s: %s", tmpDir, err)
		}
		if _, err := os.Stat(tmpEnvFilepath); errors.Is(err, os.ErrNotExist) {
			err := os.Mkdir(tmpEnvFilepath, os.ModePerm)
			assert.NoErrorf(t, err, "Failed to create tmp  %s/.env: %s", tmpDir, err)
		}

		err = os.Chdir(tmpDir)
		assert.NoErrorf(t, err, "Failed to change working dir: %s", err)

		var out bytes.Buffer
		err = runApp(context.Background(), &out)
		assert.Error(t, err, "Expected for error")
		assert.Containsf(
			t, err.Error(), "Error loading .env file",
			"Expected for Load config error, got: %s", err,
		)
	})

	t.Run("Run with wrong sql driver", func(t *testing.T) {
		_ = os.Setenv("DEKANAT_DB_DRIVER_NAME", "dummy-not-exist")
		_ = os.Setenv("PRIMARY_DEKANAT_DB_DSN", os.TempDir()+"/test-sqlite.db")
		defer os.Unsetenv("DEKANAT_DB_DRIVER_NAME")

		var out bytes.Buffer
		err := runApp(context.Background(), &out)

		expectedError := "sql: unknown driver \"dummy-not-exist\" (forgotten import?)"

		assert.Error(t, err, "Expected for error")
		assert.Equalf(t, expectedError, err.Error(), "Expected for another error, got %s", err)
		assert.Regexp(t,
			`^\{"time":"[^"]+","level":"ERROR","msg":"connection to the primary Dekanat DB failed","took":"[^"]+",`+
				`"error":"sql: unknown driver \\"dummy-not-exist\\" \(forgotten import\?\)"\}\n$`,
			out.String(),
		)
	})

	t.Run("Run with an AWS profile that does not exist", func(t *testing.T) {
		t.Setenv("PRIMARY_DEKANAT_DB_DSN", "dummy")
		t.Setenv("KAFKA_HOST", "dummy")
		awsConfigDir := t.TempDir()
		t.Setenv("AWS_CONFIG_FILE", awsConfigDir+"/config")
		t.Setenv("AWS_SHARED_CREDENTIALS_FILE", awsConfigDir+"/credentials")
		t.Setenv("AWS_PROFILE", "not-exist")

		var out bytes.Buffer
		err := runApp(context.Background(), &out)

		assert.ErrorContains(t, err, "not-exist")
		assert.Empty(t, out.String(), "no connection is opened")
	})
}

// assertComponentLog asserts that log writes to out, as component.
func assertComponentLog(t *testing.T, out *bytes.Buffer, log *slog.Logger, component string) {
	out.Reset()
	log.Info("test")
	assert.Equal(t, `{"level":"INFO","msg":"test","component":"`+component+`"}`+"\n", out.String())
}

func TestMakeEventLoop(t *testing.T) {
	pool := [ConnectionPoolSize]*sql.DB{}
	for i := 0; i < ConnectionPoolSize; i++ {
		pool[i], _, _ = sqlmock.New()
	}

	config := &Config{
		dekanatDbDriverName:          "",
		kafkaHost:                    "",
		primaryDekanatDbDSN:          "",
		primaryDekanatPingAttempts:   0,
		primaryDekanatPingDelay:      0,
		primaryDekanatReconnectDelay: 0,
		kafkaTimeout:                 0,
		kafkaAttempts:                0,
		sqsQueueUrl:                  "",
		storageDir:                   "",
	}

	awsCfg := aws.Config{}

	out := &bytes.Buffer{}
	eventloop := MakeEventLoop(logging.NewWithoutTime(out), &pool, config, awsCfg)

	assert.IsType(t, &EventLoop{}, eventloop, "Expected for EventLoop type")

	assert.IsType(t, &eventFetcher{}, eventloop.fetcher, "Expected for EventDeleter type")
	assert.IsType(t, &EventDeleter{}, eventloop.deleter, "Expected for EventDeleter type")

	assert.IsType(t, &CreatedLessonsImporter{}, eventloop.createdLessonsImporter, "Expected for CreatedLessonsImporter type")
	assert.IsType(t, &EditedLessonsImporter{}, eventloop.editedLessonsImporter, "Expected for EditedLessonsImporter type")
	assert.IsType(t, &UpdatedScoresImporter{}, eventloop.updatedScoresImporter, "Expected for UpdatedScoresImporter type")
	assert.IsType(t, &DeletedScoresImporter{}, eventloop.deletedScoresImporter, "Expected for DeletedScoresImporter type")

	assert.IsType(t, &CurrentYearWatcher{}, eventloop.currentYearWatcher, "Expected for CurrentYearWatcher type")

	// the reader of the year watcher and the writers of the importers are closed once the loops have stopped
	if assert.Len(t, eventloop.kafkaClients, 3) {
		assert.Same(t, eventloop.currentYearWatcher.(*CurrentYearWatcher).reader, eventloop.kafkaClients[0])
		assert.Same(t, eventloop.createdLessonsImporter.(*CreatedLessonsImporter).writer, eventloop.kafkaClients[1])
		assert.Same(t, eventloop.editedLessonsImporter.(*EditedLessonsImporter).writer, eventloop.kafkaClients[1])
		assert.Same(t, eventloop.updatedScoresImporter.(*UpdatedScoresImporter).writer, eventloop.kafkaClients[2])
		assert.Same(t, eventloop.deletedScoresImporter.(*DeletedScoresImporter).writer, eventloop.kafkaClients[2])
	}
	defer eventloop.close()

	createdLessonsImporter := eventloop.createdLessonsImporter.(*CreatedLessonsImporter)
	assertComponentLog(t, out, createdLessonsImporter.log, "created lessons importer")
	assert.Equal(t, pool[0], createdLessonsImporter.db, "Expected for same db")
	assert.IsType(t, &MaxLessonId{}, createdLessonsImporter.editScoresMaxLessonId, "Expected for MaxLessonId type")

	editedLessonsImporter := eventloop.editedLessonsImporter.(*EditedLessonsImporter)
	assertComponentLog(t, out, editedLessonsImporter.log, "edited lessons importer")
	assert.Equal(t, pool[1], editedLessonsImporter.db, "Expected for same db")

	updatedScoresImporter := eventloop.updatedScoresImporter.(*UpdatedScoresImporter)
	assertComponentLog(t, out, updatedScoresImporter.log, "updated scores importer")
	assert.Equal(t, pool[2], updatedScoresImporter.db, "Expected for same db")
	assert.IsType(t, &MaxLessonId{}, updatedScoresImporter.maxLessonId, "Expected for MaxLessonId type")
	assert.Equal(t, createdLessonsImporter.editScoresMaxLessonId, updatedScoresImporter.maxLessonId)

	deletedScoresImporter := eventloop.deletedScoresImporter.(*DeletedScoresImporter)
	assertComponentLog(t, out, deletedScoresImporter.log, "deleted scores importer")
	assertComponentLog(t, out, eventloop.fetcher.(*eventFetcher).log, "fetcher")
	assertComponentLog(t, out, eventloop.deleter.(*EventDeleter).log, "deleter")
	assertComponentLog(t, out, eventloop.currentYearWatcher.(*CurrentYearWatcher).log, "current year watcher")

	out.Reset()
	eventloop.log.Info("test")
	assert.Equal(t, `{"level":"INFO","msg":"test"}`+"\n", out.String(), "the event loop logs to the logger it was given")
	assert.Equal(t, pool[3], deletedScoresImporter.db, "Expected for same db")
}

func TestHandleExitError(t *testing.T) {
	t.Run("Handle exit error", func(t *testing.T) {
		var actualExitCode int
		var out bytes.Buffer

		testCases := map[error]int{
			errors.New("dummy error"): ExitCodeMainError,
			nil:                       0,
		}

		for err, expectedCode := range testCases {
			out.Reset()
			actualExitCode = handleExitError(&out, err)

			assert.Equalf(
				t, expectedCode, actualExitCode,
				"Expect handleExitError(%v) = %d, actual: %d",
				err, expectedCode, actualExitCode,
			)
			if err == nil {
				assert.Empty(t, out.String(), "Error is not empty")
			} else {
				assert.Regexp(t, `^\{"time":"[^"]+","level":"ERROR","msg":"service failed","error":"dummy error"\}\n$`, out.String())
			}
		}
	})
}
