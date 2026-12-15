package clientframework

import (
	"bytes"
	"context"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestUserCountMetricsSyncer_Execute(t *testing.T) {
	expectCount := uint64(221)

	userRepository := mocks.NewUserRepositoryInterface(t)
	userRepository.On("GetUserCount", mock.Anything).Return(expectCount, nil).Times(2)

	out := &bytes.Buffer{}
	userCountMetricsSyncer := UserCountMetricsSyncer{
		log:            logging.NewWithoutTime(out),
		userRepository: userRepository,
	}

	userSyncInterval = time.Second

	ctx, cancel := context.WithTimeout(context.Background(), time.Second*3)

	wg := &sync.WaitGroup{}

	wg.Add(1)
	go userCountMetricsSyncer.Execute(ctx, wg)

	runtime.Gosched()
	time.Sleep(time.Millisecond * 100)
	assert.Equal(t, expectCount, userCount.Get())

	time.Sleep(userSyncInterval)
	cancel()

	wg.Wait()

	assert.Equal(t, expectCount, userCount.Get())
	userRepository.AssertNumberOfCalls(t, "GetUserCount", 2)
	synced := `{"level":"INFO","msg":"user count synced","users":221}` + "\n"
	assert.Equal(t, synced+synced, out.String())
}

func TestUserCountMetricsSyncer_ExecuteError(t *testing.T) {
	expectedError := errors.New("expected error")
	previousCount := userCount.Get()

	userRepository := mocks.NewUserRepositoryInterface(t)
	userRepository.On("GetUserCount", mock.Anything).Return(uint64(0), expectedError).Once()

	out := &bytes.Buffer{}
	userCountMetricsSyncer := UserCountMetricsSyncer{
		log:            logging.NewWithoutTime(out),
		userRepository: userRepository,
	}

	userSyncInterval = time.Minute

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	wg := &sync.WaitGroup{}
	wg.Add(1)
	userCountMetricsSyncer.Execute(ctx, wg)
	wg.Wait()

	assert.Equal(t, previousCount, userCount.Get())
	assert.Equal(t, `{"level":"ERROR","msg":"user count sync failed","error":"expected error"}`+"\n", out.String())
}
