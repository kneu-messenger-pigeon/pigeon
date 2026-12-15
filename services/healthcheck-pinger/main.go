package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const contentType = "text/plain"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer stop()

	// a wrong LOG_LEVEL stops it, as a wrong DOCKER_HOST does
	logLevel, err := logging.ParseLevel(os.Getenv("LOG_LEVEL"))
	if err != nil {
		panic(err)
	}
	log := logging.New(os.Stdout, logLevel)

	composeProjectName := os.Getenv("COMPOSE_PROJECT_NAME")

	timeInterval, _ := strconv.Atoi(os.Getenv("INTERVAL"))
	if timeInterval <= 0 {
		timeInterval = 60
	}
	ticker := time.NewTicker(time.Duration(timeInterval) * time.Second)

	healthCheckSuccessPingUrl := os.Getenv("HEALTHCHECK_PING_URL")
	healthCheckErrorPingUrl := strings.TrimRight(healthCheckSuccessPingUrl, "/") + "/fail"

	ignoreServices := parseIgnoreServices(os.Getenv("IGNORE_SERVICES"))

	errorThreshold, _ := strconv.Atoi(os.Getenv("ERROR_THRESHOLD"))

	log.Info("started",
		"compose_project_name", composeProjectName,
		"ping_url", redactPingUrl(healthCheckSuccessPingUrl),
		"ignore_services", strings.Join(ignoreServices, ", "),
		"interval", (time.Duration(timeInterval) * time.Second).String(),
		"error_threshold", errorThreshold,
	)

	httpClient := &http.Client{
		Timeout: time.Second * 5,
	}

	// The client negotiates the API version with the daemon on its first request.
	cli, err := client.New(client.FromEnv)
	if err != nil {
		panic(err)
	}

	var containers client.ContainerListResult
	var dockerContainer container.Summary

	options := client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", "com.docker.compose.project="+composeProjectName),
	}

	runningServices := make([]string, 0)
	exitedServices := make([]string, 0)
	unhealthyServices := make([]string, 0)

	var errorString string
	errorCount := 0
	for {
		containers, err = cli.ContainerList(ctx, options)

		// a signal that stops the pinger while it lists the containers cancels the list: the pinger stops, and the
		// check is not reported, as a fail ping with the error of the cancelled list would report the project down
		if ctx.Err() != nil {
			return
		}

		runningServices = make([]string, 0, len(containers.Items))
		exitedServices = make([]string, 0, len(containers.Items))
		unhealthyServices = make([]string, 0, len(containers.Items))

		for _, dockerContainer = range containers.Items {
			if ignoreServices.Contains(dockerContainer.Labels["com.docker.compose.service"]) {
				continue
			} else if strings.Contains(dockerContainer.Status, "unhealthy") {
				unhealthyServices = append(unhealthyServices, dockerContainer.Labels["com.docker.compose.service"])
			} else if dockerContainer.State == container.StateRunning {
				runningServices = append(runningServices, dockerContainer.Labels["com.docker.compose.service"])
			} else {
				exitedServices = append(exitedServices, dockerContainer.Labels["com.docker.compose.service"])
			}
		}

		// the error of the ping only: the one of the list has a record of its own
		var pingErr error
		if err == nil && len(runningServices) > 0 && len(unhealthyServices) == 0 && len(exitedServices) == 0 {
			errorCount = 0
			pingErr = ping(httpClient, healthCheckSuccessPingUrl, strings.Join(runningServices, "\n"))
		} else {
			errorCount++

			if err != nil {
				// below ERROR_THRESHOLD the fail ping is held back, and the next tick lists the containers again
				level := slog.LevelWarn
				if errorCount >= errorThreshold {
					level = slog.LevelError
				}
				log.Log(ctx, level, "containers list failed", "failures", errorCount, "error", err)
			}

			errorString = fmt.Sprintf("%v", err) + "\n" +
				strings.Join(exitedServices, "\n") + "\n" +
				strings.Join(unhealthyServices, "\n")

			errorString = strings.Trim(
				strings.Replace(errorString, "<nil>\n", "", 1),
				"\n",
			)

			if errorCount >= errorThreshold {
				pingErr = ping(httpClient, healthCheckErrorPingUrl, errorString)
			}
		}

		if pingErr != nil {
			log.Error("ping failed", "error", pingErr)
		}

		select {
		case <-ctx.Done():
			return

		case <-ticker.C:
		}
	}
}

// ping posts body to pingUrl. It closes the response: an unclosed body keeps its connection, and the goroutines
// of the connection, open for good. Its error, which is logged, names the URL without its path.
func ping(client *http.Client, pingUrl string, body string) error {
	response, err := client.Post(pingUrl, contentType, strings.NewReader(body))
	if err == nil {
		_ = response.Body.Close()
	}

	var urlError *url.Error
	if errors.As(err, &urlError) {
		urlError.URL = redactPingUrl(urlError.URL)
	}
	return err
}

// redactPingUrl keeps the scheme and host of a ping URL. Its path is the key of the check: whoever has it can
// report the check as up or down, so it stays out of the logs.
func redactPingUrl(pingUrl string) string {
	parsed, err := url.Parse(pingUrl)
	if err != nil || parsed.Host == "" {
		return "(not a URL)"
	}
	return parsed.Scheme + "://" + parsed.Host + "/…"
}

type IgnoreServices []string

func parseIgnoreServices(value string) (ignoreServices IgnoreServices) {
	for _, item := range strings.Split(
		strings.Replace(
			strings.Trim(value, " ,;"),
			";", ",", -1,
		),
		",",
	) {
		item = strings.Trim(item, " ")
		if item != "" {
			ignoreServices = append(ignoreServices, item)
		}
	}
	return
}

func (ignoreServices *IgnoreServices) Contains(value string) bool {
	for _, item := range *ignoreServices {
		if item == value {
			return true
		}
	}
	return false
}
