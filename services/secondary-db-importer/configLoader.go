package main

import (
	"errors"
	"fmt"
	"github.com/joho/godotenv"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/services/secondary-db-importer/watcher"
	"log/slog"
	"os"
	"strconv"
	"time"
)

type Config struct {
	dekanatDbDriverName   string
	kafkaHost             string
	secondaryDekanatDbDSN string
	kafkaTimeout          time.Duration
	kafkaAttempts         int
	workerPoolSize        int
	watcher               watcher.Config
	// logLevel is the lowest level of the records the service writes: LOG_LEVEL, all of them by default.
	logLevel slog.Level
}

func loadConfig(envFilename string) (Config, error) {
	if envFilename != "" {
		err := godotenv.Load(envFilename)
		if err != nil {
			return Config{}, errors.New(fmt.Sprintf("Error loading %s file: %s", envFilename, err))
		}
	}

	kafkaTimeout, err := strconv.Atoi(os.Getenv("KAFKA_TIMEOUT"))
	if kafkaTimeout == 0 || err != nil {
		kafkaTimeout = 10
	}

	kafkaAttempts, err := strconv.Atoi(os.Getenv("KAFKA_ATTEMPTS"))
	if err != nil {
		kafkaAttempts = 0 // kafka-go makes 3 attempts
	}

	workerPoolSize, err := strconv.Atoi(os.Getenv("WORKER_POOL_SIZE"))
	if workerPoolSize <= 0 || err != nil {
		workerPoolSize = 4
	}

	pauseAfterSuccess, err := strconv.ParseInt(os.Getenv("PAUSE_AFTER_SUCCESS"), 10, 0)
	if pauseAfterSuccess == 0 || err != nil {
		pauseAfterSuccess = 600
	}

	pauseAfterError, err := strconv.ParseInt(os.Getenv("PAUSE_AFTER_ERROR"), 10, 0)
	if pauseAfterError == 0 || err != nil {
		pauseAfterError = 60
	}

	errorCountToBreak, err := strconv.Atoi(os.Getenv("ERROR_COUNT_TO_BREAK"))
	if errorCountToBreak == 0 || err != nil {
		errorCountToBreak = 3
	}

	logLevel, err := logging.ParseLevel(os.Getenv("LOG_LEVEL"))
	if err != nil {
		return Config{}, err
	}

	config := Config{
		logLevel:              logLevel,
		dekanatDbDriverName:   os.Getenv("DEKANAT_DB_DRIVER_NAME"),
		secondaryDekanatDbDSN: os.Getenv("SECONDARY_DEKANAT_DB_DSN"),
		kafkaHost:             os.Getenv("KAFKA_HOST"),
		kafkaTimeout:          time.Second * time.Duration(kafkaTimeout),
		kafkaAttempts:         kafkaAttempts,
		workerPoolSize:        workerPoolSize,
		watcher: watcher.Config{
			StorageFile:       os.Getenv("STORAGE_FILE"),
			PauseAfterSuccess: time.Second * time.Duration(pauseAfterSuccess),
			PauseAfterError:   time.Second * time.Duration(pauseAfterError),
			ErrorCountToBreak: errorCountToBreak,
		},
	}

	if config.dekanatDbDriverName == "" {
		config.dekanatDbDriverName = "firebirdsql"
	}

	if config.secondaryDekanatDbDSN == "" {
		return Config{}, errors.New("empty SECONDARY_DEKANAT_DB_DSN")
	}

	if config.kafkaHost == "" {
		return Config{}, errors.New("empty KAFKA_HOST")
	}

	if config.watcher.StorageFile == "" {
		config.watcher.StorageFile = "storage.json"
	}

	return config, nil
}
