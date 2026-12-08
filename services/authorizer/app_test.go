package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/stretchr/testify/assert"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

// freeAddress returns a local address no one listens on.
func freeAddress(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	address := listener.Addr().String()
	_ = listener.Close()
	return address
}

func setRunAppEnv(t *testing.T, listen string) {
	t.Setenv("AUTHORIZER_PUBLIC_URL", expectedConfig.publicUrl)
	t.Setenv("LISTEN", listen)
	t.Setenv("KAFKA_HOST", expectedConfig.kafkaHost)
	t.Setenv("KNEU_CLIENT_ID", strconv.Itoa(int(expectedConfig.kneuClientId)))
	t.Setenv("KNEU_CLIENT_SECRET", expectedConfig.kneuClientSecret)
	t.Setenv("JWT_SECRET_KEY", string(expectedConfig.jwtSecretKey))
	t.Setenv("APP_SECRET", expectedConfig.appSecret)
	t.Setenv("AUTH_STATE_LIFETIME", "15m")
}

func TestRunApp(t *testing.T) {
	t.Run("serves until the context is done", func(t *testing.T) {
		listen := freeAddress(t)
		setRunAppEnv(t, listen)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var out bytes.Buffer
		appDone := make(chan error, 1)
		go func() {
			appDone <- runApp(ctx, &out)
		}()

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
		assert.True(t, healthy, "the authorizer does not answer")

		cancel()
		select {
		case err := <-appDone:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("runApp has not returned after the context was cancelled")
		}

		_, err := net.Dial("tcp", listen)
		assert.Error(t, err, "the listener is not closed")
		assert.Empty(t, out.String())
		assert.Equal(t, "authorizer", victoriametricsinit.LastInstance)
	})

	t.Run("address in use", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)
		defer listener.Close()
		setRunAppEnv(t, listener.Addr().String())

		err = runApp(context.Background(), &bytes.Buffer{})

		assert.ErrorContains(t, err, "listen tcp "+listener.Addr().String()+": ")
	})

	t.Run("Run with wrong env file", func(t *testing.T) {
		previousWd, err := os.Getwd()
		assert.NoErrorf(t, err, "Failed to get working dir: %s", err)
		tmpDir := t.TempDir()
		tmpEnvFilepath := tmpDir + "/.env"

		defer func() {
			_ = os.Chdir(previousWd)
			_ = os.Remove(tmpEnvFilepath)
			_ = os.Remove(tmpDir)
		}()

		if _, err := os.Stat(tmpDir); errors.Is(err, os.ErrNotExist) {
			err := os.Mkdir(tmpDir, os.ModePerm)
			assert.NoErrorf(t, err, "Failed to create tmp dir %s: %s", tmpDir, err)
		}
		if _, err := os.Stat(tmpEnvFilepath); errors.Is(err, os.ErrNotExist) {
			err := os.Mkdir(tmpEnvFilepath, os.ModePerm)
			assert.NoErrorf(t, err, "Failed to create tmp  %s/.env: %s", tmpDir, err)
		}

		err = os.Chdir(tmpDir)
		assert.NoErrorf(t, err, "Failed to change working dir: %s", err)

		var out bytes.Buffer
		err = runApp(context.Background(), &out)

		assert.Error(t, err, "Expected for error")
		assert.Containsf(
			t, err.Error(), "Error loading .env file",
			"Expected for Load config error, got: %s", err,
		)
	})
}

func TestServe(t *testing.T) {
	// serveInBackground serves handler on a new local listener until ctx is done
	serveInBackground := func(ctx context.Context, out io.Writer, handler http.Handler) (string, <-chan error) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)
		served := make(chan error, 1)
		go func() {
			served <- serve(ctx, out, listener, handler)
		}()
		return listener.Addr().String(), served
	}
	// get requests the address and sends the body of the response, or the error, to the returned channel
	get := func(address string) <-chan string {
		responses := make(chan string, 1)
		go func() {
			response, err := http.Get("http://" + address + "/")
			if err != nil {
				responses <- err.Error()
				return
			}
			body, _ := io.ReadAll(response.Body)
			_ = response.Body.Close()
			responses <- string(body)
		}()
		return responses
	}

	t.Run("a request in progress finishes", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(entered)
			<-release
			_, _ = io.WriteString(w, "done")
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var out bytes.Buffer
		address, served := serveInBackground(ctx, &out, handler)

		response := get(address)
		<-entered
		cancel()

		select {
		case <-served:
			t.Fatal("serve has returned before the request in progress finished")
		case <-time.After(50 * time.Millisecond):
		}

		close(release)
		assert.Equal(t, "done", <-response)
		select {
		case err := <-served:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("serve has not returned after the request finished")
		}
		assert.Empty(t, out.String())
	})

	t.Run("a request still in progress after the timeout is cut", func(t *testing.T) {
		previousShutdownTimeout := shutdownTimeout
		shutdownTimeout = 20 * time.Millisecond
		t.Cleanup(func() { shutdownTimeout = previousShutdownTimeout })

		entered := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			close(entered)
			<-release
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var out bytes.Buffer
		address, served := serveInBackground(ctx, &out, handler)

		get(address)
		<-entered
		cancel()

		select {
		case err := <-served:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("serve has not returned after the shutdown timeout")
		}
		assert.Equal(t, "Requests still in progress after 20ms are cut: context deadline exceeded\n", out.String())
	})

	t.Run("listener fails", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)
		_ = listener.Close()

		err = serve(context.Background(), &bytes.Buffer{}, listener, http.NotFoundHandler())

		assert.ErrorIs(t, err, net.ErrClosed)
	})
}

func TestHandleExitError(t *testing.T) {
	t.Run("Handle exit error", func(t *testing.T) {
		var actualExitCode int
		var out bytes.Buffer

		testCases := map[error]int{
			errors.New("dummy error"): ExitCodeMainError,
			nil:                       0,
		}

		for err, expectedCode := range testCases {
			out.Reset()
			actualExitCode = handleExitError(&out, err)

			assert.Equalf(
				t, expectedCode, actualExitCode,
				"Expect handleExitError(%v) = %d, actual: %d",
				err, expectedCode, actualExitCode,
			)
			if err == nil {
				assert.Empty(t, out.String(), "Error is not empty")
			} else {
				assert.Contains(t, out.String(), err.Error(), "error output hasn't error description")
			}
		}
	})
}
