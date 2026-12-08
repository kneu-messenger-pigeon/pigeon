package clientframework

import (
	"bytes"
	"context"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"io"
	"testing"
	"time"
)

func TestNewServiceContainer(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		out := &bytes.Buffer{}
		config := BaseConfig{
			clientName:                  "test-client",
			appSecret:                   "test-secret",
			kafkaHost:                   "localhost",
			kafkaTimeout:                0,
			kafkaAttempts:               0,
			scoreStorageApiHost:         "localhost:8080",
			authorizerHost:              "localhost:8081",
			repeatScoreChangesTimeframe: time.Second * 1533,
			commitThreshold:             953,
			redisOptions: &redis.Options{
				Network:    "tcp",
				Addr:       "localhost:6379",
				ClientName: "test",
			},
		}

		serviceContainer := NewServiceContainer(config, out)

		assert.NotNil(t, serviceContainer.DebugLogger)
		assert.IsType(t, &DebugLogger{}, serviceContainer.DebugLogger)
		assert.Equal(t, out, serviceContainer.DebugLogger.out)
		assert.Equal(t, config.debug, serviceContainer.DebugLogger.enabled)

		assert.NotEmpty(t, serviceContainer.UserRepository)
		assert.NotEmpty(t, serviceContainer.UserRepository.redis)
		assert.Equal(t, out, serviceContainer.UserRepository.out)

		assert.NotEmpty(t, serviceContainer.UserCountMetricsSyncer)
		assert.IsType(t, &UserCountMetricsSyncer{}, serviceContainer.UserCountMetricsSyncer)

		userCountMetricsSyncer := serviceContainer.UserCountMetricsSyncer.(*UserCountMetricsSyncer)
		assert.Equal(t, serviceContainer.UserRepository, userCountMetricsSyncer.userRepository)
		assert.Equal(t, out, userCountMetricsSyncer.out)

		assert.NotEmpty(t, serviceContainer.UserLogoutHandler)
		assert.NotEmpty(t, serviceContainer.UserLogoutHandler.writer)
		assert.Equal(t, events.WriterCompression, serviceContainer.UserLogoutHandler.writer.(*kafka.Writer).Compression)
		assert.Equal(t, config.clientName, serviceContainer.UserLogoutHandler.Client)
		assert.Equal(t, out, serviceContainer.UserLogoutHandler.out)

		assert.NotNil(t, serviceContainer.AuthorizerClient)
		assert.Equal(t, config.authorizerHost, serviceContainer.AuthorizerClient.Host)
		assert.Equal(t, config.clientName, serviceContainer.AuthorizerClient.ClientName)
		assert.Equal(t, config.appSecret, serviceContainer.AuthorizerClient.Secret)

		assert.NotNil(t, serviceContainer.ScoreClient)
		assert.Equal(t, config.scoreStorageApiHost, serviceContainer.ScoreClient.Host)

		assert.NotNil(t, serviceContainer.UserAuthorizedEventProcessor)
		assert.IsType(t, &KafkaConsumerProcessor{}, serviceContainer.UserAuthorizedEventProcessor)
		userAuthorizedEventProcessor := serviceContainer.UserAuthorizedEventProcessor.(*KafkaConsumerProcessor)
		assert.NotNil(t, userAuthorizedEventProcessor.reader)
		assert.Equal(t, out, userAuthorizedEventProcessor.out)
		assert.Equal(t, config.commitThreshold, userAuthorizedEventProcessor.commitThreshold)
		assert.False(t, userAuthorizedEventProcessor.disabled)
		assert.NotNil(t, userAuthorizedEventProcessor.handler)
		assert.IsType(t, &UserAuthorizedEventHandler{}, userAuthorizedEventProcessor.handler)

		userAuthorizedEventHandler := userAuthorizedEventProcessor.handler.(*UserAuthorizedEventHandler)
		assert.Equal(t, serviceContainer.UserRepository, userAuthorizedEventHandler.repository)
		assert.Equal(t, serviceContainer, userAuthorizedEventHandler.serviceContainer)
		assert.Equal(t, out, userAuthorizedEventHandler.out)
		assert.Equal(t, config.clientName, userAuthorizedEventHandler.clientName)
		assert.IsType(t, &PendingAuthorizationStorage{}, userAuthorizedEventHandler.pendingStorage)
		assert.NotNil(t, userAuthorizedEventHandler.pendingStorage.(*PendingAuthorizationStorage).redis)
		assert.Same(t, userAuthorizedEventHandler, serviceContainer.UserAuthorizationConfirmer)

		assert.NotNil(t, serviceContainer.ScoreChangedEventProcessorPool)
		for i := 0; i < ScoreChangedEventProcessorCount; i++ {
			assert.IsType(t, &KafkaConsumerProcessor{}, serviceContainer.ScoreChangedEventProcessorPool[i])
			scoreChangedEventProcessor := serviceContainer.ScoreChangedEventProcessorPool[i].(*KafkaConsumerProcessor)
			assert.NotNil(t, scoreChangedEventProcessor.reader)
			assert.Equal(t, out, scoreChangedEventProcessor.out)
			assert.Equal(t, config.commitThreshold, scoreChangedEventProcessor.commitThreshold)
			assert.False(t, scoreChangedEventProcessor.disabled)
			assert.NotNil(t, scoreChangedEventProcessor.handler)

			assert.IsType(t, &ScoreChangedEventHandler{}, scoreChangedEventProcessor.handler)
			scoreChangedEventHandler := scoreChangedEventProcessor.handler.(*ScoreChangedEventHandler)
			assert.Equal(t, serviceContainer.DebugLogger, scoreChangedEventHandler.debugLogger)
			assert.Equal(t, serviceContainer.UserRepository, scoreChangedEventHandler.repository)
			assert.Equal(t, out, scoreChangedEventHandler.out)
			assert.Equal(t, serviceContainer, scoreChangedEventHandler.serviceContainer)

			assert.IsType(t, &ScoreChangeEventComposer{}, scoreChangedEventHandler.scoreChangedEventComposer)
			scoreChangedEventComposer := scoreChangedEventHandler.scoreChangedEventComposer.(*ScoreChangeEventComposer)
			assert.Equal(t, config.repeatScoreChangesTimeframe, scoreChangedEventComposer.storageExpire)
			assert.NotEmpty(t, scoreChangedEventComposer.redis)
			assert.Equal(t, out, scoreChangedEventComposer.out)

			assert.IsType(t, &ScoreChangedStateStorage{}, scoreChangedEventHandler.scoreChangedStateStorage)
			scoreChangedStateStorage := scoreChangedEventHandler.scoreChangedMessageIdStorage.(*ScoreChangedMessageIdStorage)
			assert.Equal(t, config.repeatScoreChangesTimeframe, scoreChangedStateStorage.storageExpire)
			assert.NotEmpty(t, scoreChangedStateStorage.redis)

			assert.IsType(t, &ScoreChangedMessageIdStorage{}, scoreChangedEventHandler.scoreChangedMessageIdStorage)
			scoreChangedMessageIdStorage := scoreChangedEventHandler.scoreChangedMessageIdStorage.(*ScoreChangedMessageIdStorage)
			assert.Equal(t, config.repeatScoreChangesTimeframe, scoreChangedMessageIdStorage.storageExpire)
			assert.NotEmpty(t, scoreChangedMessageIdStorage.redis)
			assert.Equal(t, out, scoreChangedMessageIdStorage.out)
		}

		assert.NotNil(t, serviceContainer.WelcomeAnonymousDelayedDeleter)
		assert.IsType(t, &delayeddeleter.Deleter{}, serviceContainer.WelcomeAnonymousDelayedDeleter)

		assert.NotNil(t, serviceContainer.Executor)
		assert.IsType(t, &Executor{}, serviceContainer.Executor)
		assert.Equal(t, serviceContainer, serviceContainer.Executor.serviceContainer)
		assert.Equal(t, out, serviceContainer.Executor.out)

		assert.Nil(t, serviceContainer.ClientController)
	})
}

func TestServiceContainer_SetController(t *testing.T) {
	controller := mocks.NewClientControllerInterface(t)

	deleter := mocks.NewDeleterInterface(t)
	deleter.On("SetHandler", controller).Return()

	serviceContainer := &ServiceContainer{
		WelcomeAnonymousDelayedDeleter: deleter,
	}

	serviceContainer.SetController(controller)
	assert.Equal(t, controller, serviceContainer.ClientController)
}

func TestServiceContainer_Close(t *testing.T) {
	config := BaseConfig{
		clientName: "test-client",
		// no Kafka and no Redis listen there: the clients fail to connect, and close all the same
		kafkaHost:    "127.0.0.1:1",
		redisOptions: &redis.Options{Addr: "127.0.0.1:1"},
	}
	serviceContainer := NewServiceContainer(config, &bytes.Buffer{})

	assert.NoError(t, serviceContainer.Close())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	readers := []events.ReaderInterface{serviceContainer.UserAuthorizedEventProcessor.(*KafkaConsumerProcessor).reader}
	for _, processor := range serviceContainer.ScoreChangedEventProcessorPool {
		readers = append(readers, processor.(*KafkaConsumerProcessor).reader)
	}
	for _, reader := range readers {
		_, err := reader.FetchMessage(ctx)
		assert.ErrorIs(t, err, io.EOF, "the reader is not closed")
	}

	err := serviceContainer.UserLogoutHandler.Handle("1")
	assert.ErrorIs(t, err, io.ErrClosedPipe, "the writer is not closed")

	assert.ErrorIs(t, serviceContainer.UserRepository.redis.Ping(ctx).Err(), redis.ErrClosed, "the Redis client is not closed")
}
