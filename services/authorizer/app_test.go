package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/berejant/go-kneu"
	"github.com/golang-jwt/jwt/v5"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/authorizerapi"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/stretchr/testify/assert"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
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
		// JSON lines of all the levels: no LOG_LEVEL is set
		assert.Regexp(t,
			`^\{"time":"[^"]+","level":"INFO","msg":"server started","address":"`+regexp.QuoteMeta(listen)+`"\}\n`+
				`\{"time":"[^"]+","level":"INFO","msg":"server stopped","took":"[0-9.]+m?s"\}\n$`,
			out.String(),
		)
		assert.Equal(t, "authorizer", victoriametricsinit.LastInstance)
	})

	t.Run("LOG_LEVEL above INFO", func(t *testing.T) {
		listen := freeAddress(t)
		setRunAppEnv(t, listen)
		t.Setenv("LOG_LEVEL", "warn")

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var out bytes.Buffer

		err := runApp(ctx, &out)

		assert.NoError(t, err)
		assert.Empty(t, out.String(), "the start and the stop are INFO records")
	})

	t.Run("wrong LOG_LEVEL", func(t *testing.T) {
		setRunAppEnv(t, freeAddress(t))
		t.Setenv("LOG_LEVEL", "verbose")

		var out bytes.Buffer
		err := runApp(context.Background(), &out)

		assert.EqualError(t, err, `LOG_LEVEL "verbose": expected debug, info, warn or error`)
		assert.Empty(t, out.String())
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

func TestNewApiController(t *testing.T) {
	config := Config{
		publicUrl:        "https://pigeon.com",
		kneuBaseUri:      "https://auth.kneu.test",
		kneuClientId:     7,
		kneuClientSecret: "test-client-secret",
		jwtSecretKey:     []byte("test-jwt-secret"),
	}

	t.Run("KNEU clients", func(t *testing.T) {
		log := logging.NewWithoutTime(&bytes.Buffer{})
		writer := mocks.NewWriterInterface(t)

		controller := newApiController(log, config, writer)

		assert.Same(t, log, controller.log)
		assert.Equal(t, config, controller.config)
		assert.Same(t, writer, controller.writer)
		assert.NotNil(t, controller.countCache)

		oauthClient, ok := controller.oauthClient.(*kneu.OauthClient)
		if assert.True(t, ok, "the OAuth client is a *kneu.OauthClient") && assert.NotNil(t, oauthClient.HttpClient) {
			assert.Equal(t, kneu.DefaultTimeout, oauthClient.HttpClient.Timeout)
			assert.Equal(t, &kneu.OauthClient{
				BaseUri:      "https://auth.kneu.test",
				ClientId:     7,
				ClientSecret: "test-client-secret",
				HttpClient:   oauthClient.HttpClient,
			}, oauthClient)

			apiClient, ok := controller.apiClientFactory("test-access-token").(*kneu.ApiClient)
			if assert.True(t, ok, "the API client is a *kneu.ApiClient") {
				assert.Equal(t, &kneu.ApiClient{
					BaseUri:     "https://auth.kneu.test",
					AccessToken: "test-access-token",
					HttpClient:  oauthClient.HttpClient,
				}, apiClient)
				// one HTTP client for both
				assert.Same(t, oauthClient.HttpClient, apiClient.HttpClient)
			}
		}
	})

	// a KNEU that does not answer fails the login once the timeout of the HTTP client is over, or at once when the
	// browser goes away
	for _, testCase := range []struct {
		name          string
		hangingUri    string
		expectedMsg   string
		expectedError string
	}{
		{name: "token", hangingUri: "/oauth/token", expectedMsg: "kneu token request failed", expectedError: "Помилка отримання токена"},
		{name: "user", hangingUri: "/api/user/me", expectedMsg: "kneu user request failed", expectedError: "Помилка отримання даних користувача"},
	} {
		// login serves a login, with the context ctx, against a KNEU that answers at once but for the request to
		// hangingUri: it calls onHang, then waits 5 seconds or until the client gives up. timeout is the timeout of
		// the HTTP client of both KNEU clients. It returns the records written, the response and how long it took.
		login := func(t *testing.T, ctx context.Context, timeout time.Duration, onHang func()) (string, *httptest.ResponseRecorder, time.Duration) {
			kneuServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != testCase.hangingUri {
					_, _ = io.WriteString(w, `{"access_token":"test-access-token","token_type":"Bearer","expires_in":7200,"user_id":999}`)
					return
				}
				// the server cancels r.Context() on disconnect only once the body is read
				_, _ = io.Copy(io.Discard, r.Body)
				onHang()
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
				}
			}))
			t.Cleanup(kneuServer.Close)

			kneuConfig := config
			kneuConfig.kneuBaseUri = kneuServer.URL
			out := &bytes.Buffer{}
			controller := newApiController(logging.NewWithoutTime(out), kneuConfig, mocks.NewWriterInterface(t))
			controller.oauthClient.(*kneu.OauthClient).HttpClient.Timeout = timeout
			router := controller.setupRouter()

			state, err := controller.buildState(authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
				},
				Client:       "telegram",
				ClientUserId: "999",
				RedirectUri:  testBotDeepLink,
			})
			assert.NoError(t, err)

			startTime := time.Now()
			w := httptest.NewRecorder()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "/complete?code=qwerty1234&state="+state, nil)
			router.ServeHTTP(w, req)

			return out.String(), w, time.Since(startTime)
		}

		t.Run("KNEU "+testCase.name+" request timeout", func(t *testing.T) {
			// the request that answers must end within the timeout too, so it is long enough for a loaded machine
			// and still far less than the 5 seconds the hanging request waits
			out, w, took := login(t, context.Background(), time.Second, func() {})

			assert.Less(t, took, 4*time.Second, "the login waited for KNEU")
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), testCase.expectedError)
			assert.Regexp(t,
				`^\{"level":"ERROR","msg":"`+testCase.expectedMsg+`","error":"[^\n]*`+
					regexp.QuoteMeta(testCase.hangingUri)+`[^\n]*Client\.Timeout exceeded[^\n]*"\}\n$`,
				out,
			)
		})

		t.Run("KNEU "+testCase.name+" request canceled", func(t *testing.T) {
			// the browser goes away while KNEU prepares the answer, long before kneu.DefaultTimeout is over
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			out, w, took := login(t, ctx, kneu.DefaultTimeout, cancel)

			assert.Less(t, took, 4*time.Second, "the login waited for KNEU")
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), testCase.expectedError)
			assert.Regexp(t,
				`^\{"level":"ERROR","msg":"`+testCase.expectedMsg+`","error":"[^\n]*`+
					regexp.QuoteMeta(testCase.hangingUri)+`[^\n]*context canceled"\}\n$`,
				out,
			)
		})
	}
}

func TestServe(t *testing.T) {
	// serveInBackground serves handler on a new local listener until ctx is done
	serveInBackground := func(ctx context.Context, out io.Writer, handler http.Handler) (string, <-chan error) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)
		served := make(chan error, 1)
		go func() {
			served <- serve(ctx, logging.NewWithoutTime(out), listener, handler)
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
		assert.Regexp(t,
			`^\{"level":"INFO","msg":"server started","address":"`+regexp.QuoteMeta(address)+`"\}\n`+
				`\{"level":"INFO","msg":"server stopped","took":"[0-9.]+m?s"\}\n$`,
			out.String(),
		)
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
		assert.Regexp(t,
			`^\{"level":"INFO","msg":"server started","address":"`+regexp.QuoteMeta(address)+`"\}\n`+
				`\{"level":"ERROR","msg":"requests in progress cut","timeout":"20ms","error":"context deadline exceeded"\}\n`+
				`\{"level":"INFO","msg":"server stopped","took":"[0-9.]+m?s"\}\n$`,
			out.String(),
		)
	})

	t.Run("a panic of the handler is an ERROR record", func(t *testing.T) {
		handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("boom")
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var out bytes.Buffer
		address, served := serveInBackground(ctx, &out, handler)

		// the server drops the connection
		assert.Contains(t, <-get(address), "EOF")
		cancel()

		select {
		case err := <-served:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("serve has not returned after the context was cancelled")
		}
		// one record, not the plain text of the standard logger on stderr
		assert.Regexp(t,
			`^\{"level":"INFO","msg":"server started","address":"`+regexp.QuoteMeta(address)+`"\}\n`+
				`\{"level":"ERROR","msg":"http server error","error":"http: panic serving 127\.0\.0\.1:[0-9]+: boom\\ngoroutine [^"]+"\}\n`+
				`\{"level":"INFO","msg":"server stopped","took":"[0-9.]+m?s"\}\n$`,
			out.String(),
		)
	})

	t.Run("listener fails", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		assert.NoError(t, err)
		_ = listener.Close()

		out := &bytes.Buffer{}
		err = serve(context.Background(), logging.NewWithoutTime(out), listener, http.NotFoundHandler())

		assert.ErrorIs(t, err, net.ErrClosed)
		assert.Equal(t, `{"level":"INFO","msg":"server started","address":"`+listener.Addr().String()+`"}`+"\n", out.String())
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
				assert.Regexp(t, `^\{"time":"[^"]+","level":"ERROR","msg":"service failed","error":"dummy error"\}\n$`, out.String())
			}
		}
	})
}
