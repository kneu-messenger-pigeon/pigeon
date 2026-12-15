package api

import (
	"bytes"
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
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
			served <- Serve(ctx, discardLog, listener, redisClient)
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

		err = Serve(context.Background(), discardLog, listener, redisClient)

		assert.ErrorIs(t, err, net.ErrClosed)
	})

	t.Run("a failed accept, which the server retries, is a WARN record", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		out := &bytes.Buffer{}
		served := make(chan error, 1)
		go func() {
			// the server logs the failed accept and retries it
			served <- Serve(ctx, logging.NewWithoutTime(out), &failingOnceListener{Listener: listener}, redisClient)
		}()

		response, err := http.Get("http://" + listener.Addr().String() + "/healthcheck")
		if assert.NoError(t, err) {
			_ = response.Body.Close()
			assert.Equal(t, http.StatusOK, response.StatusCode)
		}

		cancel()
		select {
		case err = <-served:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("Serve has not returned after the context was cancelled")
		}
		// one record, not the plain text of the standard logger on stderr
		assert.Equal(t,
			`{"level":"WARN","msg":"http server error","error":"http: Accept error: too many open files; retrying in 5ms"}`+"\n",
			out.String(),
		)
	})
}

// failingOnceListener fails its first Accept with a temporary error, as a process out of file descriptors.
type failingOnceListener struct {
	net.Listener
	failed bool
}

func (listener *failingOnceListener) Accept() (net.Conn, error) {
	if !listener.failed {
		listener.failed = true
		return nil, temporaryError{}
	}
	return listener.Listener.Accept()
}

// temporaryError is a net.Error that http.Server retries.
type temporaryError struct{}

func (temporaryError) Error() string   { return "too many open files" }
func (temporaryError) Timeout() bool   { return false }
func (temporaryError) Temporary() bool { return true }
