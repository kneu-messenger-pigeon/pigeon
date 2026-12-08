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
	"strings"
	"syscall"
	"testing"
	"time"
)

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
		defer func() {
			assert.NotNil(t, recover())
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

		runWithDockerCompose(t, "unhealthy")

		assert.True(t, gock.IsDone())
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

		runWithDockerCompose(t, "healthy")

		assert.True(t, gock.IsDone())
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

		runWithDockerCompose(t, "exited")

		assert.True(t, gock.IsDone())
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

		runMain(2)
		assert.True(t, gock.IsDone())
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

		runMain(1)
		assert.True(t, gock.IsDone())
	})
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
