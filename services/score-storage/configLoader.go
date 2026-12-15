package main

import (
	"errors"
	"fmt"
	"github.com/joho/godotenv"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/services/score-storage/writer"
	"log/slog"
	"os"
	"strconv"
	"time"
)

type Config struct {
	redisDsn      string
	listenAddress string
	writer        writer.Config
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

	logLevel, err := logging.ParseLevel(os.Getenv("LOG_LEVEL"))
	if err != nil {
		return Config{}, err
	}

	config := Config{
		logLevel:      logLevel,
		redisDsn:      os.Getenv("REDIS_DSN"),
		listenAddress: os.Getenv("LISTEN"),
		writer: writer.Config{
			KafkaHost:     os.Getenv("KAFKA_HOST"),
			KafkaTimeout:  time.Second * time.Duration(kafkaTimeout),
			KafkaAttempts: kafkaAttempts,
		},
	}

	if config.redisDsn == "" {
		return Config{}, errors.New("empty REDIS_DSN")
	}

	if config.listenAddress == "" {
		return Config{}, errors.New("empty LISTEN")
	}

	if config.writer.KafkaHost == "" {
		return Config{}, errors.New("empty KAFKA_HOST")
	}

	return config, nil
}
