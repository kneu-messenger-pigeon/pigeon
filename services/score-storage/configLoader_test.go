package main

import (
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/services/score-storage/writer"
	"github.com/stretchr/testify/assert"
	"log/slog"
	"os"
	"testing"
	"time"
)

var envNames = []string{"REDIS_DSN", "LISTEN", "KAFKA_HOST", "KAFKA_TIMEOUT", "KAFKA_ATTEMPTS", "LOG_LEVEL"}

var expectedConfig = Config{
	redisDsn:      "redis://REDIS:6379",
	listenAddress: ":8080",
	writer: writer.Config{
		KafkaHost:     "KAFKA:9999",
		KafkaTimeout:  time.Second * 5,
		KafkaAttempts: 2,
	},
	logLevel: slog.LevelDebug,
}

var expectedEnv = map[string]string{
	"REDIS_DSN":      "redis://REDIS:6379",
	"LISTEN":         ":8080",
	"KAFKA_HOST":     "KAFKA:9999",
	"KAFKA_TIMEOUT":  "5",
	"KAFKA_ATTEMPTS": "2",
}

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
		// out of the package: `go test` does not cache the result of a test that changes the
		// directory it runs in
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

	t.Run("Defaults", func(t *testing.T) {
		unsetEnv(t, envNames...)
		setEnv(t, map[string]string{"REDIS_DSN": "redis://REDIS:6379", "LISTEN": ":80", "KAFKA_HOST": "KAFKA:9999"})

		config, err := loadConfig("")

		assert.NoError(t, err)
		assert.Equal(t, writer.Config{KafkaHost: "KAFKA:9999", KafkaTimeout: time.Second * 10}, config.writer)
		assert.Equal(t, slog.LevelDebug, config.logLevel)
	})

	t.Run("LOG_LEVEL", func(t *testing.T) {
		unsetEnv(t, envNames...)
		setEnv(t, expectedEnv)
		t.Setenv("LOG_LEVEL", "error")

		config, err := loadConfig("")

		assert.NoError(t, err)
		assert.Equal(t, slog.LevelError, config.logLevel)

		t.Setenv("LOG_LEVEL", "trace")
		config, err = loadConfig("")

		assert.EqualError(t, err, `LOG_LEVEL "trace": expected debug, info, warn or error`)
		assert.Equal(t, Config{}, config)
	})

	for _, name := range []string{"REDIS_DSN", "LISTEN", "KAFKA_HOST"} {
		t.Run("Empty "+name, func(t *testing.T) {
			unsetEnv(t, envNames...)
			setEnv(t, expectedEnv)
			t.Setenv(name, "")

			config, err := loadConfig("")

			assert.EqualError(t, err, "empty "+name)
			assert.Equal(t, Config{}, config)
		})
	}

	t.Run("NotExistConfigFile", func(t *testing.T) {
		unsetEnv(t, envNames...)

		config, err := loadConfig("not-exists.env")

		assert.EqualError(t, err, "Error loading not-exists.env file: open not-exists.env: no such file or directory")
		assert.Equal(t, Config{}, config)
	})
}
