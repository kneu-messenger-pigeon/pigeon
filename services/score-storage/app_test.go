package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/alicebob/miniredis/v2"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/kneu-messenger-pigeon/pigeon/services/score-storage/writer"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// no Kafka listens there: dialing it fails at once
const unreachableKafkaHost = "127.0.0.1:1"

// freeAddress returns a local address no one listens on.
func freeAddress(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	address := listener.Addr().String()
	_ = listener.Close()
	return address
}

func TestRunApp(t *testing.T) {
	t.Run("writer and api run until cancelled, config from .env", func(t *testing.T) {
		unsetEnv(t, envNames...)
		listen := freeAddress(t)
		dir := t.TempDir()
		envFileContent := "REDIS_DSN=redis://" + miniredis.RunT(t).Addr() + "\n" +
			"LISTEN=" + listen + "\n" +
			"KAFKA_HOST=" + unreachableKafkaHost + "\n"
		assert.NoError(t, os.WriteFile(dir+"/.env", []byte(envFileContent), 0644))
		t.Chdir(dir)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		out := &syncBuffer{}
		appDone := make(chan error, 1)
		go func() {
			appDone <- runApp(ctx, out)
		}()

		// the API answers once the process is up
		healthy := false
		for deadline := time.Now().Add(10 * time.Second); !healthy && time.Now().Before(deadline); {
			response, err := http.Get("http://" + listen + "/healthcheck")
			if err == nil {
				healthy = response.StatusCode == http.StatusOK
				_ = response.Body.Close()
			}
			if !healthy {
				time.Sleep(10 * time.Millisecond)
			}
		}
		assert.True(t, healthy, "the API does not answer")

		startDeadline := time.Now().Add(10 * time.Second)
		for strings.Count(out.String(), "connector started") < writer.ConnectorPoolSize && time.Now().Before(startDeadline) {
			time.Sleep(10 * time.Millisecond)
		}

		cancel()
		select {
		case err := <-appDone:
			assert.NoError(t, err)
		case <-time.After(30 * time.Second):
			t.Fatalf("runApp has not returned after the context was cancelled, output:\n%s", out.String())
		}

		output := out.String()
		assert.Equal(t, 2, strings.Count(output, `"level":"INFO","msg":"connector started","component":"writer","consumer":"*writer.ScoreWriter"}`), output)
		assert.Contains(t, output, `"level":"INFO","msg":"connector started","component":"writer","consumer":"*writer.KafkaToRedisMetaEventsConnector"}`)
		assert.NotContains(t, output, `"msg":"redis ping failed"`)
		assert.Equal(t, "score-storage", victoriametricsinit.LastInstance)
	})

	t.Run("Redis is unreachable", func(t *testing.T) {
		unsetEnv(t, envNames...)
		setEnv(t, map[string]string{
			"REDIS_DSN":  "redis://127.0.0.1:1",
			"LISTEN":     freeAddress(t),
			"KAFKA_HOST": unreachableKafkaHost,
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var out syncBuffer
		err := runApp(ctx, &out)

		assert.NoError(t, err)
		assert.Regexp(t, `^\{"time":"[^"]+","level":"WARN","msg":"redis ping failed","error":"`, out.String())
	})

	t.Run("go-redis writes its lines as records", func(t *testing.T) {
		unsetEnv(t, envNames...)
		setEnv(t, map[string]string{
			"REDIS_DSN":  "redis://127.0.0.1:1",
			"LISTEN":     freeAddress(t),
			"KAFKA_HOST": unreachableKafkaHost,
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var out syncBuffer
		assert.NoError(t, runApp(ctx, &out))

		// the logger of go-redis is one for the process: a client made after runApp writes to out too
		client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialerRetries: 1})
		defer client.Close()
		assert.Error(t, client.Ping(context.Background()).Err())

		assert.Regexp(
			t,
			`(?m)^\{"time":"[^"]+","level":"WARN","msg":"go-redis","module":"go-redis",`+
				`"text":"redis: connection pool: failed to dial after 1 attempts: dial tcp 127.0.0.1:1: [^"]+"\}$`,
			out.String(),
		)
	})

	t.Run("address in use", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)
		defer listener.Close()

		unsetEnv(t, envNames...)
		setEnv(t, map[string]string{
			"REDIS_DSN":  "redis://127.0.0.1:1",
			"LISTEN":     listener.Addr().String(),
			"KAFKA_HOST": unreachableKafkaHost,
		})

		var out bytes.Buffer
		err = runApp(context.Background(), &out)

		assert.ErrorContains(t, err, "listen tcp "+listener.Addr().String()+": ")
		assert.Empty(t, out.String())
	})

	t.Run("wrong redis DSN", func(t *testing.T) {
		unsetEnv(t, envNames...)
		setEnv(t, map[string]string{"REDIS_DSN": "//", "LISTEN": ":80", "KAFKA_HOST": unreachableKafkaHost})

		err := runApp(context.Background(), &bytes.Buffer{})

		assert.EqualError(t, err, "redis: invalid URL scheme: ")
	})

	t.Run("wrong env file", func(t *testing.T) {
		unsetEnv(t, envNames...)
		dir := t.TempDir()
		assert.NoError(t, os.Mkdir(dir+"/.env", 0755))
		t.Chdir(dir)

		err := runApp(context.Background(), &bytes.Buffer{})

		assert.ErrorContains(t, err, "Failed to load config: Error loading .env file: ")
	})
}

func TestHandleExitError(t *testing.T) {
	var out bytes.Buffer
	assert.Equal(t, ExitCodeMainError, handleExitError(&out, errors.New("dummy error")))
	assert.Regexp(t, `^\{"time":"[^"]+","level":"ERROR","msg":"service failed","error":"dummy error"\}\n$`, out.String())

	out.Reset()
	assert.Equal(t, 0, handleExitError(&out, nil))
	assert.Empty(t, out.String())
}

// syncBuffer is a bytes.Buffer that is safe for concurrent use.
type syncBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}
