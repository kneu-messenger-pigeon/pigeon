package main

import (
	"errors"
	"github.com/h2non/gock"
	"github.com/stretchr/testify/assert"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// captureStdout makes a file os.Stdout, where main() writes its records, until the test ends, and returns a
// function that reads what was written to it.
func captureStdout(t *testing.T) func() string {
	file, err := os.CreateTemp(t.TempDir(), "stdout")
	assert.NoError(t, err)
	origStdout := os.Stdout
	os.Stdout = file
	t.Cleanup(func() {
		os.Stdout = origStdout
		_ = file.Close()
	})
	return func() string {
		content, err := os.ReadFile(file.Name())
		assert.NoError(t, err)
		return string(content)
	}
}

// startedRecord is the pattern of the first record of main(): the configuration, with the ping URL redacted.
func startedRecord(composeProjectName string, pingHost string, ignoreServices string, interval string) string {
	return `\{"time":"[^"]+","level":"INFO","msg":"started","compose_project_name":"` + regexp.QuoteMeta(composeProjectName) +
		`","ping_url":"https://` + regexp.QuoteMeta(pingHost) + `/…","ignore_services":"` + regexp.QuoteMeta(ignoreServices) +
		`","interval":"` + interval + `","error_threshold":0\}\n`
}

// runMain runs main() until it has sent the given number of pings. main() checks
// the containers and pings in a loop until SIGINT. Sent on a timer, the signal could
// interrupt a check still in progress, so the gock observer sends it while main()
// sends the last ping, matched or not: main() then returns instead of waiting for
// the next tick, and a wrong ping fails the test rather than hanging it.
func runMain(pings int) {
	sent := 0
	gock.Observe(func(*http.Request, gock.Mock) {
		sent++
		if sent == pings {
			_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
		}
	})
	defer gock.Observe(nil)

	main()
}

func TestMainFunc(t *testing.T) {
	runWithDockerCompose := func(t *testing.T, testCase string) {
		projectName := "test-" + testCase
		composeFile := "tests/docker-compose-" + testCase + ".yml"
		t.Setenv("COMPOSE_PROJECT_NAME", projectName)

		// Docker Compose reads the file and the test does not, so `go test`, which reruns a cached
		// test only when a file the test read changed, would not see it: the test stats it.
		if _, err := os.Stat(composeFile); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command(
			"docker", "compose",
			"-f", composeFile,
			"--project-name", projectName,
			"up", "-d",
		)

		err := cmd.Run()
		if err != nil {
			log.Panic(err)
		}

		time.Sleep(time.Second * 2)
		runMain(1)

		cmd = exec.Command(
			"docker", "compose",
			"-f", composeFile,
			"--project-name", projectName,
			"down",
			"--remove-orphans", "--volumes",
			"--timeout", "1",
		)

		err = cmd.Run()
		if err != nil {
			log.Panic(err)
		}
	}

	t.Run("Wrong docker host", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "wronghost")
		t.Setenv("COMPOSE_PROJECT_NAME", "test-wrong-host")
		t.Setenv("HEALTHCHECK_PING_URL", "https://mock-healthcheck.io/wrong-host/")
		stdout := captureStdout(t)
		defer func() {
			assert.NotNil(t, recover())
			assert.Regexp(t, `^`+startedRecord("test-wrong-host", "mock-healthcheck.io", "", "1m0s")+`$`, stdout())
		}()
		main()
	})

	t.Run("Wrong LOG_LEVEL", func(t *testing.T) {
		t.Setenv("LOG_LEVEL", "verbose")
		stdout := captureStdout(t)
		defer func() {
			err, _ := recover().(error)
			assert.EqualError(t, err, `LOG_LEVEL "verbose": expected debug, info, warn or error`)
			assert.Empty(t, stdout())
		}()
		main()
	})

	t.Run("Unhealthy", func(t *testing.T) {
		mockHealthCheckIo := "https://mock-healthcheck.io/unhelathy-test/"
		t.Setenv("HEALTHCHECK_PING_URL", mockHealthCheckIo)
		gock.New(mockHealthCheckIo).
			Post("/fail").
			Times(1).
			BodyString("alpine-unhealthy").
			Reply(200)
		defer gock.Off()
		stdout := captureStdout(t)

		runWithDockerCompose(t, "unhealthy")

		assert.True(t, gock.IsDone())
		assert.Regexp(t, `^`+startedRecord("test-unhealthy", "mock-healthcheck.io", "", "1m0s")+`$`, stdout())
	})

	t.Run("Healthy", func(t *testing.T) {
		mockHealthCheckIo := "https://mock-healthcheck.io/healthy-test/"
		gock.New(mockHealthCheckIo).
			Post("/").
			Times(1).
			BodyString("alpine-healthy").
			Reply(200)
		defer gock.Off()

		t.Setenv("HEALTHCHECK_PING_URL", mockHealthCheckIo)
		stdout := captureStdout(t)

		runWithDockerCompose(t, "healthy")

		assert.True(t, gock.IsDone())
		assert.Regexp(t, `^`+startedRecord("test-healthy", "mock-healthcheck.io", "", "1m0s")+`$`, stdout())
	})

	t.Run("Exited", func(t *testing.T) {
		mockHealthCheckIo := "https://mock-healthcheck.io/exited-test/"
		gock.New(mockHealthCheckIo).
			Post("/fail").
			Times(1).
			BodyString("alpine-exited").
			Reply(200)
		defer gock.Off()

		t.Setenv("HEALTHCHECK_PING_URL", mockHealthCheckIo)
		t.Setenv("IGNORE_SERVICES", "alpine-unhealthy")
		stdout := captureStdout(t)

		runWithDockerCompose(t, "exited")

		assert.True(t, gock.IsDone())
		assert.Regexp(t, `^`+startedRecord("test-exited", "mock-healthcheck.io", "alpine-unhealthy", "1m0s")+`$`, stdout())
	})

	t.Run("Loop-and-empty-services", func(t *testing.T) {
		mockHealthCheckIo := "https://mock-healthcheck.io/loop/"
		gock.New(mockHealthCheckIo).
			Post("/fail").
			Times(2).
			BodyString("").
			Reply(0).SetError(errors.New("error"))

		defer gock.Off()

		t.Setenv("COMPOSE_PROJECT_NAME", "test-loop")
		t.Setenv("HEALTHCHECK_PING_URL", mockHealthCheckIo)
		t.Setenv("INTERVAL", "2")
		stdout := captureStdout(t)

		runMain(2)
		assert.True(t, gock.IsDone())
		// the ping fails, and its error does not name the key of the check
		pingFailed := `\{"time":"[^"]+","level":"ERROR","msg":"ping failed","error":"Post \\"https://mock-healthcheck.io/…\\": error"\}\n`
		assert.Regexp(t, `^`+startedRecord("test-loop", "mock-healthcheck.io", "", "2s")+pingFailed+pingFailed+`$`, stdout())
	})

	t.Run("Docker error", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "tcp://docker-host:2376")

		mockHealthCheckIo := "https://mock-healthcheck.io/docker-error"
		gock.New(mockHealthCheckIo).
			Post("/fail").
			Times(1).
			BodyString("^failed to connect to the docker API at tcp://docker-host:2376: .*").
			Reply(200)
		defer gock.Off()

		t.Setenv("COMPOSE_PROJECT_NAME", "test-docker-error")
		t.Setenv("HEALTHCHECK_PING_URL", mockHealthCheckIo)
		t.Setenv("INTERVAL", "10")
		// the records of the levels below ERROR are left out: the one of the start
		t.Setenv("LOG_LEVEL", "error")
		stdout := captureStdout(t)

		runMain(1)
		assert.True(t, gock.IsDone())
		assert.Regexp(t, `^`+containersListFailedRecord("ERROR", 1)+`$`, stdout())
	})

	t.Run("Signal while the containers are listed", func(t *testing.T) {
		// a Docker API that sends SIGINT when it is asked for the list of the containers, and answers it only once
		// the request is cancelled: the signal comes while main() lists the containers
		dockerApi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/containers/json") {
				_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
				<-r.Context().Done()
			}
			// any other request is the ping of the API version negotiation: 200
		}))
		defer dockerApi.Close()
		t.Setenv("DOCKER_HOST", "tcp://"+dockerApi.Listener.Addr().String())

		// either ping, the success or the fail one, matches it
		mockHealthCheckIo := "https://mock-healthcheck.io/signal-while-listed/"
		gock.New(mockHealthCheckIo).
			Post("/").
			Reply(200)
		defer gock.Off()

		t.Setenv("COMPOSE_PROJECT_NAME", "test-signal-while-listed")
		t.Setenv("HEALTHCHECK_PING_URL", mockHealthCheckIo)
		stdout := captureStdout(t)

		main()

		// the pinger stops: no fail ping of the cancelled list, and no record of its error
		assert.True(t, gock.IsPending(), "a ping was sent")
		assert.Regexp(t, `^`+startedRecord("test-signal-while-listed", "mock-healthcheck.io", "", "1m0s")+`$`, stdout())
	})

	t.Run("Docker error below ERROR_THRESHOLD", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "tcp://docker-host:2376")

		mockHealthCheckIo := "https://mock-healthcheck.io/docker-error-threshold"
		gock.New(mockHealthCheckIo).
			Post("/fail").
			Times(1).
			BodyString("^failed to connect to the docker API at tcp://docker-host:2376: .*").
			Reply(200)
		defer gock.Off()

		t.Setenv("COMPOSE_PROJECT_NAME", "test-docker-error-threshold")
		t.Setenv("HEALTHCHECK_PING_URL", mockHealthCheckIo)
		t.Setenv("INTERVAL", "1")
		// the first failed list holds back the fail ping, the second sends it
		t.Setenv("ERROR_THRESHOLD", "2")
		// the record of the start is left out, the WARN one is not
		t.Setenv("LOG_LEVEL", "warn")
		stdout := captureStdout(t)

		runMain(1)
		assert.True(t, gock.IsDone())
		// one record for each failed list, and none for the ping: the error of the list is not written twice
		assert.Regexp(t, `^`+containersListFailedRecord("WARN", 1)+containersListFailedRecord("ERROR", 2)+`$`, stdout())
	})
}

// containersListFailedRecord is the pattern of the record of a list of the containers that failed because the
// Docker API at tcp://docker-host:2376 does not answer.
func containersListFailedRecord(level string, failures int) string {
	return `\{"time":"[^"]+","level":"` + level + `","msg":"containers list failed","failures":` + strconv.Itoa(failures) +
		`,"error":"failed to connect to the docker API at tcp://docker-host:2376: [^\n]+"\}\n`
}

func TestRedactPingUrl(t *testing.T) {
	assert.Equal(t, "https://hc-ping.com/…", redactPingUrl("https://hc-ping.com/5c2a9e3e-key"))
	assert.Equal(t, "(not a URL)", redactPingUrl(""))
	assert.Equal(t, "(not a URL)", redactPingUrl("%zz"))
}

func TestPingErrorWithoutKey(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	pingUrl := server.URL + "/5c2a9e3e-key"
	server.Close()

	err := ping(&http.Client{Timeout: time.Second}, pingUrl, "")

	assert.Error(t, err)
	assert.NotContains(t, err.Error(), "5c2a9e3e-key")
	assert.Contains(t, err.Error(), strings.TrimPrefix(server.URL, "http://")+"/…")
}
