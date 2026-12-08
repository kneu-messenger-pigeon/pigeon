package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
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

	composeProjectName := os.Getenv("COMPOSE_PROJECT_NAME")
	_, _ = fmt.Fprintln(os.Stdout, "COMPOSE_PROJECT_NAME: "+composeProjectName)

	timeInterval, _ := strconv.Atoi(os.Getenv("INTERVAL"))
	if timeInterval <= 0 {
		timeInterval = 60
	}
	ticker := time.NewTicker(time.Duration(timeInterval) * time.Second)

	healthCheckSuccessPingUrl := os.Getenv("HEALTHCHECK_PING_URL")
	healthCheckErrorPingUrl := strings.TrimRight(healthCheckSuccessPingUrl, "/") + "/fail"

	_, _ = fmt.Fprintln(os.Stdout, "HEALTHCHECK_PING_URL: "+redactPingUrl(healthCheckSuccessPingUrl))

	ignoreServices := parseIgnoreServices(os.Getenv("IGNORE_SERVICES"))
	_, _ = fmt.Fprintln(os.Stdout, "IGNORE_SERVICES: "+strings.Join(ignoreServices, ", "))

	errorThreshold, _ := strconv.Atoi(os.Getenv("ERROR_THRESHOLD"))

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

		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
		}

		if err == nil && len(runningServices) > 0 && len(unhealthyServices) == 0 && len(exitedServices) == 0 {
			errorCount = 0
			err = ping(httpClient, healthCheckSuccessPingUrl, strings.Join(runningServices, "\n"))
		} else {
			errorCount++

			errorString = fmt.Sprintf("%v", err) + "\n" +
				strings.Join(exitedServices, "\n") + "\n" +
				strings.Join(unhealthyServices, "\n")

			errorString = strings.Trim(
				strings.Replace(errorString, "<nil>\n", "", 1),
				"\n",
			)

			if errorCount >= errorThreshold {
				err = ping(httpClient, healthCheckErrorPingUrl, errorString)
			}
		}

		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
		}

		select {
		case <-ctx.Done():
			return

		case <-ticker.C:
		}
	}
}

// ping posts body to pingUrl. It closes the response: an unclosed body keeps its connection, and the goroutines
// of the connection, open for good. Its error, which is printed, names the URL without its path.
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
