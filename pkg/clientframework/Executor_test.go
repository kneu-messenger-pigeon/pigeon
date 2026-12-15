package clientframework

import (
	"bytes"
	"context"
	"errors"
	"github.com/go-redis/redismock/v9"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/delayeddeleter/contracts"
	eventsMocks "github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"sync"
	"sync/atomic"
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

// closeRecordingRedis is a Redis client that records its Close.
type closeRecordingRedis struct {
	redis.UniversalClient
	closed atomic.Bool
}

func (client *closeRecordingRedis) Close() error {
	client.closed.Store(true)
	return client.UniversalClient.Close()
}

// executorTest is an Executor of stubbed components.
type executorTest struct {
	executor               *Executor
	out                    *bytes.Buffer
	redis                  *closeRecordingRedis
	redisMock              redismock.ClientMock
	writer                 *eventsMocks.WriterInterface
	processor              *executorComponentStub
	clientController       *executorComponentStub
	userCountMetricsSyncer *executorComponentStub
	deleter                *executorComponentStub
}

func newExecutorTest(t *testing.T) *executorTest {
	redisClient, redisMock := redismock.NewClientMock()
	redisMock.MatchExpectationsInOrder(true)
	redisMock.ExpectPing().SetVal("PONG")
	redisMock.ExpectSave().SetVal("OK")

	test := &executorTest{
		out:                    &bytes.Buffer{},
		redis:                  &closeRecordingRedis{UniversalClient: redisClient},
		redisMock:              redisMock,
		writer:                 eventsMocks.NewWriterInterface(t),
		processor:              &executorComponentStub{},
		clientController:       &executorComponentStub{},
		userCountMetricsSyncer: &executorComponentStub{},
		deleter:                &executorComponentStub{},
	}

	processorPool := [ScoreChangedEventProcessorCount]KafkaConsumerProcessorInterface{}
	for i := 0; i < len(processorPool); i++ {
		processorPool[i] = test.processor
	}

	test.executor = &Executor{
		log: logging.NewWithoutTime(test.out),
		serviceContainer: &ServiceContainer{
			UserRepository: &UserRepository{
				redis: test.redis,
			},
			UserLogoutHandler: &UserLogoutHandler{writer: test.writer},

			UserAuthorizedEventProcessor:   test.processor,
			ScoreChangedEventProcessorPool: processorPool,
			ClientController:               test.clientController,
			UserCountMetricsSyncer:         test.userCountMetricsSyncer,
			WelcomeAnonymousDelayedDeleter: test.deleter,
		},
	}
	return test
}

// assertExecutedOnce asserts that each component has run once, Redis was saved and the clients are closed.
func (test *executorTest) assertExecutedOnce(t *testing.T) {
	assert.Equal(t, int32(1+ScoreChangedEventProcessorCount), test.processor.executeCount.Load())
	assert.Equal(t, int32(1), test.clientController.executeCount.Load())
	assert.Equal(t, int32(1), test.userCountMetricsSyncer.executeCount.Load())
	assert.Equal(t, int32(1), test.deleter.executeCount.Load())
	test.assertSavedAndClosed(t)
}

func (test *executorTest) assertSavedAndClosed(t *testing.T) {
	assert.NoError(t, test.redisMock.ExpectationsWereMet())
	assert.True(t, test.redis.closed.Load(), "the Redis client is not closed")
}

func TestExecutorExecute(t *testing.T) {
	componentCount := int32(1 + ScoreChangedEventProcessorCount + 2)

	t.Run("stops the controller after the other components, then closes the clients", func(t *testing.T) {
		test := newExecutorTest(t)
		test.writer.On("Close").Once().Return(nil)

		// all components but the controller run until ctx is done
		var started, stopped atomic.Int32
		runUntilDone := func(ctx context.Context) {
			started.Add(1)
			<-ctx.Done()
			stopped.Add(1)
		}
		test.processor.onExecute = runUntilDone
		test.userCountMetricsSyncer.onExecute = runUntilDone
		test.deleter.onExecute = runUntilDone

		var stoppedBeforeController atomic.Int32
		controllerStarted := make(chan struct{})
		test.clientController.onExecute = func(ctx context.Context) {
			close(controllerStarted)
			<-ctx.Done()
			stoppedBeforeController.Store(stopped.Load())
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		executed := make(chan struct{})
		go func() {
			defer close(executed)
			test.executor.Execute(ctx)
		}()

		<-controllerStarted
		for deadline := time.Now().Add(10 * time.Second); started.Load() < componentCount && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		cancel()

		select {
		case <-executed:
		case <-time.After(10 * time.Second):
			t.Fatal("Execute has not returned after the context was cancelled")
		}

		test.assertExecutedOnce(t)
		assert.Equal(t, componentCount, stoppedBeforeController.Load(), "the controller was stopped before the other components")
		assert.Empty(t, test.out.String())
	})

	t.Run("a component still running after the timeout", func(t *testing.T) {
		previousShutdownTimeout := shutdownTimeout
		shutdownTimeout = 20 * time.Millisecond
		t.Cleanup(func() { shutdownTimeout = previousShutdownTimeout })

		test := newExecutorTest(t)
		test.writer.On("Close").Once().Return(nil)

		// the syncer does not watch ctx
		stuck := make(chan struct{})
		defer close(stuck)
		test.userCountMetricsSyncer.onExecute = func(context.Context) { <-stuck }
		test.clientController.onExecute = func(ctx context.Context) { <-ctx.Done() }

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		test.executor.Execute(ctx)

		// the components that Execute has stopped waiting for may not even have started: do not count them
		test.assertSavedAndClosed(t)
		assert.Equal(t, `{"level":"ERROR","msg":"components still running, exit anyway","waited":"20ms"}`+"\n", test.out.String())
	})

	t.Run("a client fails to close", func(t *testing.T) {
		test := newExecutorTest(t)
		test.writer.On("Close").Once().Return(errors.New("closed already"))
		test.clientController.onExecute = func(ctx context.Context) { <-ctx.Done() }

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		test.executor.Execute(ctx)

		test.assertExecutedOnce(t)
		assert.Equal(t, `{"level":"ERROR","msg":"clients close failed","error":"closed already"}`+"\n", test.out.String())
	})

	t.Run("Redis is unreachable", func(t *testing.T) {
		test := newExecutorTest(t)
		test.redisMock.ClearExpect()
		test.redisMock.ExpectPing().SetErr(errors.New("connection refused"))
		test.redisMock.ExpectSave().SetErr(errors.New("connection refused"))
		test.writer.On("Close").Once().Return(nil)
		test.clientController.onExecute = func(ctx context.Context) { <-ctx.Done() }

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		test.executor.Execute(ctx)

		test.assertExecutedOnce(t)
		assert.Equal(
			t,
			`{"level":"WARN","msg":"redis ping failed","error":"connection refused"}`+"\n"+
				`{"level":"ERROR","msg":"redis save failed","error":"connection refused"}`+"\n",
			test.out.String(),
		)
	})
}
