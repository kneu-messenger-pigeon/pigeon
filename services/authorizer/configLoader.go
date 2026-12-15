package main

import (
	"errors"
	"fmt"
	"github.com/joho/godotenv"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	publicUrl     string
	listenAddress string
	kafkaHost     string

	kneuBaseUri      string
	kneuClientId     uint
	kneuClientSecret string

	jwtSecretKey      []byte
	authStateLifetime time.Duration

	appSecret string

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

	kneuClientId, err := strconv.ParseUint(os.Getenv("KNEU_CLIENT_ID"), 10, 0)
	if err != nil || kneuClientId < 1 {
		return Config{}, errors.New(fmt.Sprintf("Wrong KNEU client (%d) ID %s", kneuClientId, err))
	}

	authStateLifetime, err := time.ParseDuration(os.Getenv("AUTH_STATE_LIFETIME"))
	if authStateLifetime < 1 {
		return Config{}, errors.New(fmt.Sprintf("Wrong AUTH_STATE_LIFETIME %s", err))
	}

	logLevel, err := logging.ParseLevel(os.Getenv("LOG_LEVEL"))
	if err != nil {
		return Config{}, err
	}

	config := Config{
		publicUrl:     strings.TrimRight(os.Getenv("AUTHORIZER_PUBLIC_URL"), "/"),
		listenAddress: os.Getenv("LISTEN"),
		kafkaHost:     os.Getenv("KAFKA_HOST"),

		kneuBaseUri:      os.Getenv("KNEU_BASE_URI"),
		kneuClientId:     uint(kneuClientId),
		kneuClientSecret: os.Getenv("KNEU_CLIENT_SECRET"),

		jwtSecretKey:      []byte(os.Getenv("JWT_SECRET_KEY")),
		authStateLifetime: authStateLifetime,

		appSecret: os.Getenv("APP_SECRET"),

		logLevel: logLevel,
	}

	if config.publicUrl == "" {
		return Config{}, errors.New("empty AUTHORIZER_PUBLIC_URL")
	}

	if config.listenAddress == "" {
		return Config{}, errors.New("empty LISTEN")
	}

	if config.kafkaHost == "" {
		return Config{}, errors.New("empty KAFKA_HOST")
	}

	if config.kneuClientSecret == "" {
		return Config{}, errors.New("empty KNEU_CLIENT_SECRET")
	}

	// The key signs the state of the login links. It used to be derived from the time of the start and
	// KNEU_CLIENT_SECRET when it was empty: a key that a restart changed, so the links of the students who
	// were logging in stopped working, and that whoever knew the client secret could guess.
	if len(config.jwtSecretKey) == 0 {
		return Config{}, errors.New("empty JWT_SECRET_KEY")
	}

	// With an empty secret, gin's basic auth lets "pigeon:" with no password ask for login links.
	if config.appSecret == "" {
		return Config{}, errors.New("empty APP_SECRET")
	}

	return config, nil
}
