package clientframework

import (
	"bytes"
	"context"
	"github.com/go-redis/redismock/v9"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	"github.com/stretchr/testify/assert"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// executorComponentStub stands in for the components started by Executor.Execute.
// Generated testify mocks are not used here on purpose: on every call they format all arguments with fmt,
// which reads the shared *sync.WaitGroup while Executor and other components concurrently call wg.Add / wg.Done
// (reported as a data race by -race).
type executorComponentStub struct {
	// nil embedded interfaces only complete the method sets: Executor calls nothing but Execute.
	ClientControllerInterface
	KafkaConsumerProcessorInterface
	contracts.DeleterInterface

	executeCount atomic.Int32
	onExecute    func(ctx context.Context)
}

func (stub *executorComponentStub) Execute(ctx context.Context, wg *sync.WaitGroup) {
	defer wg.Done()
	stub.executeCount.Add(1)
	if stub.onExecute != nil {
		stub.onExecute(ctx)
	}
}

func TestEventLoopExecute(t *testing.T) {
	t.Run("Executor Execute", func(t *testing.T) {
		// Keep SIGINT handled by the test for its whole duration, so the signal sent below can never
		// fall back to the default action and kill the test binary, even if Executor stops handling it.
		testSignals := make(chan os.Signal, 1)
		signal.Notify(testSignals, syscall.SIGINT)
		defer signal.Stop(testSignals)

		processor := &executorComponentStub{}
		processorPool := [ScoreChangedEventProcessorCount]KafkaConsumerProcessorInterface{}
		for i := 0; i < len(processorPool); i++ {
			processorPool[i] = processor
		}

		clientController := &executorComponentStub{
			onExecute: func(ctx context.Context) {
				// Components are started only after Executor has registered its signal handler, and Executor
				// cannot unregister it before this component returns, so this SIGINT always reaches it.
				assert.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGINT))

				select {
				case <-ctx.Done():
				case <-time.After(10 * time.Second):
					t.Error("Executor did not cancel the context after SIGINT")
				}
			},
		}

		userCountMetricsSyncer := &executorComponentStub{}
		deleter := &executorComponentStub{}

		redisClient, redisMock := redismock.NewClientMock()
		redisMock.MatchExpectationsInOrder(true)

		redisMock.ExpectPing()
		redisMock.ExpectSave()

		executor := Executor{
			out: &bytes.Buffer{},
			serviceContainer: &ServiceContainer{
				UserRepository: &UserRepository{
					out:   &bytes.Buffer{},
					redis: redisClient,
				},

				UserAuthorizedEventProcessor:   processor,
				ScoreChangedEventProcessorPool: processorPool,
				ClientController:               clientController,
				UserCountMetricsSyncer:         userCountMetricsSyncer,
				WelcomeAnonymousDelayedDeleter: deleter,
			},
		}

		executor.Execute()

		assert.Equal(t, int32(1+len(processorPool)), processor.executeCount.Load())
		assert.Equal(t, int32(1), clientController.executeCount.Load())
		assert.Equal(t, int32(1), userCountMetricsSyncer.executeCount.Load())
		assert.Equal(t, int32(1), deleter.executeCount.Load())
		assert.NoError(t, redisMock.ExpectationsWereMet())
	})
}
