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

// setUserSyncInterval sets userSyncInterval for the test t and restores it when t ends, so that no test runs
// with the interval that another test set.
func setUserSyncInterval(t *testing.T, interval time.Duration) {
	t.Helper()
	previous := userSyncInterval
	userSyncInterval = interval
	t.Cleanup(func() { userSyncInterval = previous })
}

func TestUserCountMetricsSyncer_Execute(t *testing.T) {
	expectCount := uint64(221)

	userRepository := mocks.NewUserRepositoryInterface(t)
	userRepository.On("GetUserCount", mock.Anything).Return(expectCount, nil).Times(2)

	out := &bytes.Buffer{}
	userCountMetricsSyncer := UserCountMetricsSyncer{
		log:            logging.NewWithoutTime(out),
		userRepository: userRepository,
	}

	setUserSyncInterval(t, time.Second)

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

	out := newChanWriter()
	userCountMetricsSyncer := UserCountMetricsSyncer{
		log:            logging.NewWithoutTime(out),
		userRepository: userRepository,
	}

	setUserSyncInterval(t, time.Minute)

	// the sync fails while the service runs
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wg := &sync.WaitGroup{}
	wg.Add(1)
	go userCountMetricsSyncer.Execute(ctx, wg)

	assert.Equal(t, `{"level":"ERROR","msg":"user count sync failed","error":"expected error"}`+"\n", out.next(t))
	cancel()
	wg.Wait()

	assert.Equal(t, previousCount, userCount.Get())
	assert.Empty(t, out)
}

// The service stops during a sync, which fails with the error of ctx: that is no failure to log.
func TestUserCountMetricsSyncer_ExecuteCancelled(t *testing.T) {
	previousCount := userCount.Get()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	userRepository := mocks.NewUserRepositoryInterface(t)
	userRepository.On("GetUserCount", mock.Anything).Once().
		Run(func(mock.Arguments) { cancel() }).
		Return(uint64(0), context.Canceled)

	out := &bytes.Buffer{}
	userCountMetricsSyncer := UserCountMetricsSyncer{
		log:            logging.NewWithoutTime(out),
		userRepository: userRepository,
	}

	setUserSyncInterval(t, time.Minute)

	wg := &sync.WaitGroup{}
	wg.Add(1)
	userCountMetricsSyncer.Execute(ctx, wg)
	wg.Wait()

	assert.Equal(t, previousCount, userCount.Get())
	assert.Empty(t, out.String())
}

// The tests above set userSyncInterval and restore it when they end: a test after them gets the interval of the
// service.
func TestUserCountMetricsSyncer_IntervalRestored(t *testing.T) {
	assert.Equal(t, time.Hour*8, userSyncInterval)
}
