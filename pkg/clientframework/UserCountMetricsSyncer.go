package clientframework

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

var userSyncInterval = time.Hour * 8

type UserCountMetricsSyncerInterface interface {
	Execute(ctx context.Context, wg *sync.WaitGroup)
}

type UserCountMetricsSyncer struct {
	out            io.Writer
	userRepository UserRepositoryInterface
}

func (s *UserCountMetricsSyncer) Execute(ctx context.Context, wg *sync.WaitGroup) {
	ticker := time.NewTicker(userSyncInterval)

syncerLoop:
	for {
		repositoryUserCount, err := s.userRepository.GetUserCount(ctx)
		if err == nil {
			_, _ = fmt.Fprintf(s.out, "UserCountMetricsSyncer: %d \n", repositoryUserCount)
			userCount.Set(repositoryUserCount)
		} else {
			_, _ = fmt.Fprintf(s.out, "UserCountMetricsSyncer error: %v \n", err)
		}

		select {
		case <-ctx.Done():
			break syncerLoop
		case <-ticker.C:
		}
	}

	wg.Done()
}
