package api

import (
	"bytes"
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestServe(t *testing.T) {
	redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = redisClient.Close() })

	t.Run("answers until the context is done", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		served := make(chan error, 1)
		go func() {
			served <- Serve(ctx, &bytes.Buffer{}, listener, redisClient)
		}()

		response, err := http.Get("http://" + listener.Addr().String() + "/healthcheck")
		assert.NoError(t, err)
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		assert.Equal(t, http.StatusOK, response.StatusCode)
		assert.Equal(t, "health", string(body))

		cancel()
		select {
		case err = <-served:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("Serve has not returned after the context was cancelled")
		}

		_, err = net.Dial("tcp", listener.Addr().String())
		assert.Error(t, err, "the listener is not closed")
	})

	t.Run("listener fails", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)
		_ = listener.Close()

		err = Serve(context.Background(), &bytes.Buffer{}, listener, redisClient)

		assert.ErrorIs(t, err, net.ErrClosed)
	})
}
