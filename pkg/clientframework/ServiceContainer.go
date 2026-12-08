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
	"io"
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

func NewServiceContainer(config BaseConfig, out io.Writer) *ServiceContainer {
	redisClient := redis.NewClient(config.redisOptions)

	kafkaConnection := kafkaconsumer.Connection{
		Host:     config.kafkaHost,
		Timeout:  config.kafkaTimeout,
		Attempts: config.kafkaAttempts,
	}

	container := &ServiceContainer{}

	container.DebugLogger = &DebugLogger{
		out:     out,
		enabled: config.debug,
	}

	container.UserRepository = &UserRepository{
		out:   out,
		redis: redisClient,
	}

	container.UserCountMetricsSyncer = &UserCountMetricsSyncer{
		out:            out,
		userRepository: container.UserRepository,
	}

	container.UserLogoutHandler = &UserLogoutHandler{
		out:    out,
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

	userAuthorizedEventHandler := &UserAuthorizedEventHandler{
		out:              out,
		clientName:       config.clientName,
		repository:       container.UserRepository,
		pendingStorage:   &PendingAuthorizationStorage{redis: redisClient},
		serviceContainer: container,
	}
	container.UserAuthorizationConfirmer = userAuthorizedEventHandler

	container.UserAuthorizedEventProcessor = &KafkaConsumerProcessor{
		out:             out,
		commitThreshold: config.commitThreshold,
		handler:         userAuthorizedEventHandler,
		reader:          kafkaconsumer.NewReader(kafkaConnection, config.clientName, events.AuthorizedUsersTopic),
	}

	scoreChangesReaderConfig := kafkaconsumer.NewReaderConfig(kafkaConnection, config.clientName, events.ScoresChangesFeedTopic)

	for i := 0; i < len(container.ScoreChangedEventProcessorPool); i++ {
		container.ScoreChangedEventProcessorPool[i] = &KafkaConsumerProcessor{
			out:             out,
			commitThreshold: config.commitThreshold,
			reader:          kafka.NewReader(scoreChangesReaderConfig),
			handler: &ScoreChangedEventHandler{
				out:              out,
				serviceContainer: container,
				debugLogger:      container.DebugLogger,
				repository:       container.UserRepository,
				scoreClient:      container.ScoreClient,
				scoreChangedEventComposer: &ScoreChangeEventComposer{
					out:           out,
					redis:         redisClient,
					storageExpire: config.repeatScoreChangesTimeframe,
				},
				scoreChangedStateStorage: &ScoreChangedStateStorage{
					redis:         redisClient,
					storageExpire: config.repeatScoreChangesTimeframe,
				},
				scoreChangedMessageIdStorage: &ScoreChangedMessageIdStorage{
					out:           out,
					redis:         redisClient,
					storageExpire: config.repeatScoreChangesTimeframe,
				},
			},
		}
	}

	container.WelcomeAnonymousDelayedDeleter = delayeddeleter.NewWelcomeAnonymousMessageDelayedDeleter(
		redisClient, out, "welcome_anonymous_message",
	)

	container.Executor = &Executor{
		out:              out,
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
