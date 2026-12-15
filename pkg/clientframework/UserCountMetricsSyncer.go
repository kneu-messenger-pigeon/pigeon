package clientframework

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

var userSyncInterval = time.Hour * 8

type UserCountMetricsSyncerInterface interface {
	Execute(ctx context.Context, wg *sync.WaitGroup)
}

type UserCountMetricsSyncer struct {
	log            *slog.Logger
	userRepository UserRepositoryInterface
}

func (s *UserCountMetricsSyncer) Execute(ctx context.Context, wg *sync.WaitGroup) {
	ticker := time.NewTicker(userSyncInterval)

syncerLoop:
	for {
		repositoryUserCount, err := s.userRepository.GetUserCount(ctx)
		if err == nil {
			s.log.Info("user count synced", "users", repositoryUserCount)
			userCount.Set(repositoryUserCount)
		} else if ctx.Err() == nil { // a sync that the stop of the service cuts has not failed
			// the metric keeps its count until the next sync
			s.log.Error("user count sync failed", "error", err)
		}

		select {
		case <-ctx.Done():
			break syncerLoop
		case <-ticker.C:
		}
	}

	wg.Done()
}
