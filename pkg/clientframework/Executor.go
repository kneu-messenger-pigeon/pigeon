package clientframework

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// shutdownTimeout bounds the wait for the components once ctx is done: one stuck in work that does not watch
// ctx must not keep the process from exiting.
var shutdownTimeout = 20 * time.Second

type Executor struct {
	log              *slog.Logger
	serviceContainer *ServiceContainer
}

// Execute runs the components of the client until ctx is done, waits for them for shutdownTimeout at most,
// then saves Redis and closes the clients of the container.
//
// It logs a failed ping of Redis at the start (WARN: each call to Redis fails until it is up), and the
// components it gave up waiting for, a failed save of Redis and a failed close of the clients (ERROR).
//
// The Kafka consumers and the delayed deleter call the messenger through the client controller, so the
// controller is stopped after them: stopping it must not cut the messages they are sending or deleting.
func (executor *Executor) Execute(ctx context.Context) {
	container := executor.serviceContainer
	_, err := container.UserRepository.redis.Ping(context.Background()).Result()
	if err != nil {
		executor.log.Warn("redis ping failed", "error", err)
	}

	controllerCtx, stopController := context.WithCancel(context.WithoutCancel(ctx))
	defer stopController()
	controller := &sync.WaitGroup{}
	controller.Add(1)
	go container.ClientController.Execute(controllerCtx, controller)

	wg := &sync.WaitGroup{}
	wg.Add(3)
	go container.UserAuthorizedEventProcessor.Execute(ctx, wg)
	go container.UserCountMetricsSyncer.Execute(ctx, wg)
	go container.WelcomeAnonymousDelayedDeleter.Execute(ctx, wg)

	wg.Add(len(container.ScoreChangedEventProcessorPool))
	for _, scoreChangedEventProcessor := range container.ScoreChangedEventProcessorPool {
		go scoreChangedEventProcessor.Execute(ctx, wg)
	}

	<-ctx.Done()
	deadline, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	stopped := waitUntil(deadline, wg)
	stopController()
	if !waitUntil(deadline, controller) || !stopped {
		executor.log.Error("components still running, exit anyway", "waited", shutdownTimeout.String())
	}

	if err = container.UserRepository.redis.Save(context.Background()).Err(); err != nil {
		executor.log.Error("redis save failed", "error", err)
	}
	if err = container.Close(); err != nil {
		executor.log.Error("clients close failed", "error", err)
	}
}

// waitUntil waits for wg until deadline is done, and reports whether wg is done.
func waitUntil(deadline context.Context, wg *sync.WaitGroup) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return true
	case <-deadline.Done():
		return false
	}
}
