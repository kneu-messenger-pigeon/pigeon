package clientframework

import (
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/authorizerclient"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreclient"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
	"log/slog"
)

const ScoreChangedEventProcessorCount = 6

type ServiceContainer struct {
	DebugLogger                    *DebugLogger
	UserRepository                 *UserRepository
	UserLogoutHandler              *UserLogoutHandler
	AuthorizerClient               *authorizerclient.Client
	ScoreClient                    *scoreclient.Client
	UserAuthorizedEventProcessor   KafkaConsumerProcessorInterface
	UserAuthorizationConfirmer     UserAuthorizationConfirmerInterface
	ScoreChangedEventProcessorPool [ScoreChangedEventProcessorCount]KafkaConsumerProcessorInterface
	WelcomeAnonymousDelayedDeleter contracts.DeleterInterface
	Executor                       *Executor
	ClientController               ClientControllerInterface
	UserCountMetricsSyncer         UserCountMetricsSyncerInterface
}

// NewServiceContainer makes the parts of the client. They log to log, made by the client from the level of
// LOG_LEVEL (BaseConfig.LogLevel), each with its name as its "component": executor, user authorized consumer,
// score changed consumer, user count syncer, delayed deleter. DebugLogger writes to log only when DEBUG=true.
func NewServiceContainer(config BaseConfig, log *slog.Logger) *ServiceContainer {
	redisClient := redis.NewClient(config.redisOptions)

	kafkaConnection := kafkaconsumer.Connection{
		Host:     config.kafkaHost,
		Timeout:  config.kafkaTimeout,
		Attempts: config.kafkaAttempts,
	}

	container := &ServiceContainer{}

	container.DebugLogger = NewDebugLogger(log, config.debug)

	container.UserRepository = &UserRepository{
		redis: redisClient,
	}

	container.UserCountMetricsSyncer = &UserCountMetricsSyncer{
		log:            log.With("component", "user count syncer"),
		userRepository: container.UserRepository,
	}

	container.UserLogoutHandler = &UserLogoutHandler{
		Client: config.clientName,
		writer: &kafka.Writer{
			Addr:        kafka.TCP(config.kafkaHost),
			Topic:       events.AuthorizedUsersTopic,
			Balancer:    &kafka.LeastBytes{},
			Compression: events.WriterCompression,
		},
	}

	container.AuthorizerClient = &authorizerclient.Client{
		Host:       config.authorizerHost,
		Secret:     config.appSecret,
		ClientName: config.clientName,
	}

	container.ScoreClient = &scoreclient.Client{
		Host: config.scoreStorageApiHost,
	}

	userAuthorizedLog := log.With("component", "user authorized consumer")
	userAuthorizedEventHandler := &UserAuthorizedEventHandler{
		log:              userAuthorizedLog,
		clientName:       config.clientName,
		repository:       container.UserRepository,
		pendingStorage:   &PendingAuthorizationStorage{redis: redisClient},
		serviceContainer: container,
	}
	container.UserAuthorizationConfirmer = userAuthorizedEventHandler

	container.UserAuthorizedEventProcessor = &KafkaConsumerProcessor{
		log:             userAuthorizedLog,
		commitThreshold: config.commitThreshold,
		handler:         userAuthorizedEventHandler,
		reader:          kafkaconsumer.NewReader(kafkaConnection, config.clientName, events.AuthorizedUsersTopic),
	}

	scoreChangesReaderConfig := kafkaconsumer.NewReaderConfig(kafkaConnection, config.clientName, events.ScoresChangesFeedTopic)

	scoreChangedLog := log.With("component", "score changed consumer")
	scoreChangedDebugLogger := container.DebugLogger.WithLogger(scoreChangedLog)
	for i := 0; i < len(container.ScoreChangedEventProcessorPool); i++ {
		container.ScoreChangedEventProcessorPool[i] = &KafkaConsumerProcessor{
			log:             scoreChangedLog,
			commitThreshold: config.commitThreshold,
			reader:          kafka.NewReader(scoreChangesReaderConfig),
			handler: &ScoreChangedEventHandler{
				log:              scoreChangedLog,
				serviceContainer: container,
				debugLogger:      scoreChangedDebugLogger,
				repository:       container.UserRepository,
				scoreClient:      container.ScoreClient,
				scoreChangedEventComposer: &ScoreChangeEventComposer{
					log:           scoreChangedLog,
					redis:         redisClient,
					storageExpire: config.repeatScoreChangesTimeframe,
				},
				scoreChangedStateStorage: &ScoreChangedStateStorage{
					redis:         redisClient,
					storageExpire: config.repeatScoreChangesTimeframe,
				},
				scoreChangedMessageIdStorage: &ScoreChangedMessageIdStorage{
					log:           scoreChangedLog,
					redis:         redisClient,
					storageExpire: config.repeatScoreChangesTimeframe,
				},
			},
		}
	}

	container.WelcomeAnonymousDelayedDeleter = delayeddeleter.NewWelcomeAnonymousMessageDelayedDeleter(
		redisClient, log.With("component", "delayed deleter"), "welcome_anonymous_message",
	)

	container.Executor = &Executor{
		log:              log.With("component", "executor"),
		serviceContainer: container,
	}

	return container
}

func (container *ServiceContainer) SetController(controller ClientControllerInterface) {
	container.ClientController = controller
	container.WelcomeAnonymousDelayedDeleter.SetHandler(controller)
}

// Close closes the clients that the container made, once the components have stopped: the readers of
// the Kafka consumers leave their consumer group, the writer of the logout events writes those it was
// given, and the Redis client closes its connections.
func (container *ServiceContainer) Close() error {
	var errs []error
	processors := append(
		[]KafkaConsumerProcessorInterface{container.UserAuthorizedEventProcessor},
		container.ScoreChangedEventProcessorPool[:]...,
	)
	for _, processor := range processors {
		// the container made the readers of its processors, so it closes them; a processor of another
		// type, as the tests give it, has none
		if consumer, isConsumer := processor.(*KafkaConsumerProcessor); isConsumer {
			errs = append(errs, consumer.Close())
		}
	}

	errs = append(errs, container.UserLogoutHandler.writer.Close(), container.UserRepository.redis.Close())
	return errors.Join(errs...)
}
