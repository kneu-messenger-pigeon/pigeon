package writer

import (
	"bytes"
	"context"
	"fmt"
	"github.com/alicebob/miniredis/v2"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	t.Run("connectors start and stop with the context", func(t *testing.T) {
		// Create and start mock Kafka server
		mockServer := NewMockKafkaServer(t)
		defer mockServer.Close()

		redisServer := miniredis.RunT(t)
		redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
		defer redisClient.Close()

		// Run writes to out from every connector goroutine, so out must be safe for concurrent use.
		out := newSyncBuffer()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		runDone := make(chan error, 1)
		go func() {
			runDone <- Run(ctx, logging.NewWithoutTime(out), Config{KafkaHost: MOCK_KAFKA_SERVER_ADDR, KafkaTimeout: time.Second * 10}, redisClient)
		}()

		// Every connector prints "connector started" once: once all of them are printed, cancel.
		startTimeout := time.After(time.Second * 30)
		for strings.Count(out.String(), "connector started") < ConnectorPoolSize {
			select {
			case <-out.written:
			case err := <-runDone:
				t.Fatalf("Run returned before all connectors started (err: %v), output:\n%s", err, out.String())
			case <-startTimeout:
				t.Fatalf("connectors are not started, output:\n%s", out.String())
			}
		}

		cancel()

		var runErr error
		select {
		case runErr = <-runDone:
		case <-time.After(time.Second * 30):
			t.Fatalf("Run has not returned after the context was cancelled, output:\n%s", out.String())
		}

		assert.NoError(t, runErr)

		outputString := out.String()
		fmt.Println(outputString)

		started := func(consumer string) string {
			return `{"level":"INFO","msg":"connector started","consumer":"` + consumer + `"}` + "\n"
		}
		assert.Equal(t, 1, strings.Count(outputString, started("*writer.KafkaToRedisMetaEventsConnector")))
		assert.Equal(t, 1, strings.Count(outputString, started("*writer.DisciplineWriter")))
		assert.Equal(t, 2, strings.Count(outputString, started("*writer.LessonWriter")))
		assert.Equal(t, 2, strings.Count(outputString, started("*writer.ScoreWriter")))
	})

	t.Run("outbox cannot be read", func(t *testing.T) {
		redisServer := miniredis.RunT(t)
		redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
		defer redisClient.Close()
		redisServer.Close()

		var out bytes.Buffer
		err := Run(context.Background(), logging.NewWithoutTime(&out), Config{KafkaHost: MOCK_KAFKA_SERVER_ADDR}, redisClient)

		assert.ErrorContains(t, err, "failed to read the outbox of the scores changes feed: ")
		// it fails before any connector starts
		assert.NotContains(t, out.String(), "connector started")
	})

	t.Run("consumer group of the former storage-writer", func(t *testing.T) {
		reader := newReader(Config{KafkaHost: MOCK_KAFKA_SERVER_ADDR}, "dummy")
		defer reader.Close()

		assert.Equal(t, "storage-writer", ConsumerGroup)
		assert.Equal(t, ConsumerGroup, reader.Config().GroupID)
	})
}

// syncBuffer is a bytes.Buffer that is safe for concurrent use.
// written receives a value after each Write, so a reader can wait for new output without polling.
type syncBuffer struct {
	mutex   sync.Mutex
	buffer  bytes.Buffer
	written chan struct{}
}

func newSyncBuffer() *syncBuffer {
	return &syncBuffer{written: make(chan struct{}, 1)}
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()

	n, err := b.buffer.Write(p)
	select {
	case b.written <- struct{}{}:
	default:
	}

	return n, err
}

func (b *syncBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()

	return b.buffer.String()
}
