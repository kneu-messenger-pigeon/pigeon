package main

import (
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/services/secondary-db-importer/watcher"
	"github.com/stretchr/testify/assert"
	"log/slog"
	"os"
	"testing"
	"time"
)

var envNames = []string{
	"DEKANAT_DB_DRIVER_NAME", "SECONDARY_DEKANAT_DB_DSN", "KAFKA_HOST", "KAFKA_TIMEOUT", "KAFKA_ATTEMPTS",
	"WORKER_POOL_SIZE", "STORAGE_FILE", "PAUSE_AFTER_SUCCESS", "PAUSE_AFTER_ERROR", "ERROR_COUNT_TO_BREAK",
	"LOG_LEVEL",
}

var expectedConfig = Config{
	dekanatDbDriverName:   "firebird-test",
	secondaryDekanatDbDSN: "USER:PASSOWORD@HOST/DATABASE",
	kafkaHost:             "KAFKA:9999",
	kafkaTimeout:          time.Second * 5,
	kafkaAttempts:         2,
	workerPoolSize:        3,
	watcher: watcher.Config{
		StorageFile:       "test-storage.json",
		PauseAfterSuccess: time.Hour * 6,
		PauseAfterError:   time.Hour,
		ErrorCountToBreak: 5,
	},
	logLevel: slog.LevelDebug,
}

var expectedEnv = map[string]string{
	"DEKANAT_DB_DRIVER_NAME":   "firebird-test",
	"SECONDARY_DEKANAT_DB_DSN": "USER:PASSOWORD@HOST/DATABASE",
	"KAFKA_HOST":               "KAFKA:9999",
	"KAFKA_TIMEOUT":            "5",
	"KAFKA_ATTEMPTS":           "2",
	"WORKER_POOL_SIZE":         "3",
	"STORAGE_FILE":             "test-storage.json",
	"PAUSE_AFTER_SUCCESS":      "21600",
	"PAUSE_AFTER_ERROR":        "3600",
	"ERROR_COUNT_TO_BREAK":     "5",
}

// unsetEnv unsets the variables for the test; they are restored after it.
func unsetEnv(t *testing.T, names ...string) {
	for _, name := range names {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
}

func setEnv(t *testing.T, env map[string]string) {
	for name, value := range env {
		t.Setenv(name, value)
	}
}

func TestLoadConfig(t *testing.T) {
	t.Run("FromEnvVars", func(t *testing.T) {
		unsetEnv(t, envNames...)
		setEnv(t, expectedEnv)

		config, err := loadConfig("")

		assert.NoError(t, err)
		assert.Equal(t, expectedConfig, config)
	})

	t.Run("FromFile", func(t *testing.T) {
		unsetEnv(t, envNames...)
		envFile := t.TempDir() + "/.env"
		var envFileContent string
		for name, value := range expectedEnv {
			envFileContent += fmt.Sprintf("%s=%s\n", name, value)
		}
		assert.NoError(t, os.WriteFile(envFile, []byte(envFileContent), 0644))

		config, err := loadConfig(envFile)

		assert.NoError(t, err)
		assert.Equal(t, expectedConfig, config)
	})

	t.Run("FileDoesNotOverrideEnvVars", func(t *testing.T) {
		unsetEnv(t, envNames...)
		t.Setenv("KAFKA_HOST", "redpanda:9092")
		envFile := t.TempDir() + "/.env"
		envFileContent := "KAFKA_HOST=KAFKA:9999\nSECONDARY_DEKANAT_DB_DSN=dsn-from-file\n"
		assert.NoError(t, os.WriteFile(envFile, []byte(envFileContent), 0644))

		config, err := loadConfig(envFile)

		assert.NoError(t, err)
		assert.Equal(t, "redpanda:9092", config.kafkaHost)
		assert.Equal(t, "dsn-from-file", config.secondaryDekanatDbDSN)
	})

	t.Run("Defaults", func(t *testing.T) {
		unsetEnv(t, envNames...)
		t.Setenv("SECONDARY_DEKANAT_DB_DSN", "dummy")
		t.Setenv("KAFKA_HOST", "dummy")

		config, err := loadConfig("")

		assert.NoError(t, err)
		assert.Equal(t, Config{
			dekanatDbDriverName:   "firebirdsql",
			secondaryDekanatDbDSN: "dummy",
			kafkaHost:             "dummy",
			kafkaTimeout:          time.Second * 10,
			kafkaAttempts:         0,
			workerPoolSize:        4,
			watcher: watcher.Config{
				StorageFile:       "storage.json",
				PauseAfterSuccess: time.Minute * 10,
				PauseAfterError:   time.Minute,
				ErrorCountToBreak: 3,
			},
			logLevel: slog.LevelDebug,
		}, config)
	})

	t.Run("LOG_LEVEL", func(t *testing.T) {
		unsetEnv(t, envNames...)
		t.Setenv("SECONDARY_DEKANAT_DB_DSN", "dummy")
		t.Setenv("KAFKA_HOST", "dummy")
		t.Setenv("LOG_LEVEL", "WARN")

		config, err := loadConfig("")

		assert.NoError(t, err)
		assert.Equal(t, slog.LevelWarn, config.logLevel)

		t.Setenv("LOG_LEVEL", "verbose")
		config, err = loadConfig("")

		assert.EqualError(t, err, `LOG_LEVEL "verbose": expected debug, info, warn or error`)
		assert.Equal(t, Config{}, config)
	})

	t.Run("InvalidNumbersGiveDefaults", func(t *testing.T) {
		for _, invalid := range []string{"not-a-number", "0"} {
			unsetEnv(t, envNames...)
			setEnv(t, map[string]string{
				"SECONDARY_DEKANAT_DB_DSN": "dummy",
				"KAFKA_HOST":               "dummy",
				"KAFKA_TIMEOUT":            invalid,
				"KAFKA_ATTEMPTS":           invalid,
				"WORKER_POOL_SIZE":         invalid,
				"PAUSE_AFTER_SUCCESS":      invalid,
				"PAUSE_AFTER_ERROR":        invalid,
				"ERROR_COUNT_TO_BREAK":     invalid,
			})

			config, err := loadConfig("")

			assert.NoError(t, err)
			assert.Equal(t, time.Second*10, config.kafkaTimeout, invalid)
			assert.Equal(t, 0, config.kafkaAttempts, invalid)
			assert.Equal(t, 4, config.workerPoolSize, invalid)
			assert.Equal(t, time.Minute*10, config.watcher.PauseAfterSuccess, invalid)
			assert.Equal(t, time.Minute, config.watcher.PauseAfterError, invalid)
			assert.Equal(t, 3, config.watcher.ErrorCountToBreak, invalid)
		}

		t.Setenv("WORKER_POOL_SIZE", "-1")
		config, err := loadConfig("")
		assert.NoError(t, err)
		assert.Equal(t, 4, config.workerPoolSize)
	})

	t.Run("EmptySecondaryDekanatDbDSN", func(t *testing.T) {
		unsetEnv(t, envNames...)
		t.Setenv("KAFKA_HOST", "dummy")

		config, err := loadConfig("")

		assert.EqualError(t, err, "empty SECONDARY_DEKANAT_DB_DSN")
		assert.Equal(t, Config{}, config)
	})

	t.Run("EmptyKafkaHost", func(t *testing.T) {
		unsetEnv(t, envNames...)
		t.Setenv("SECONDARY_DEKANAT_DB_DSN", "dummy")

		config, err := loadConfig("")

		assert.EqualError(t, err, "empty KAFKA_HOST")
		assert.Equal(t, Config{}, config)
	})

	t.Run("NotExistConfigFile", func(t *testing.T) {
		unsetEnv(t, envNames...)

		config, err := loadConfig("not-exists.env")

		assert.EqualError(t, err, "Error loading not-exists.env file: open not-exists.env: no such file or directory")
		assert.Equal(t, Config{}, config)
	})
}
