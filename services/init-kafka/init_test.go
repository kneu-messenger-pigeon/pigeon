package main

import (
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/stretchr/testify/assert"
	"log"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestInitKafka(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		expectedHealthCheckScriptContent := `#!/usr/bin/env sh
kafka-topics.sh --bootstrap-server localhost:9092 --topic "meta-events" --describe`

		containerName := "test-kafka-success"
		// out of the package: `go test` does not cache the result of a test that has just written a
		// file of the package it reads
		healthCheckFilename := t.TempDir() + "/healthcheck.sh"
		port := "17092"

		cmd := exec.Command(
			"docker", "run", "--rm", "-d",
			"--name", containerName,
			"-p", port+":19092",
			"redpandadata/redpanda:v26.3.1",
			"redpanda", "start",
			"--mode", "dev-container",
			"--smp", "1",
			"--kafka-addr", "internal://0.0.0.0:9092,external://0.0.0.0:19092",
			"--advertise-kafka-addr", "internal://localhost:9092,external://localhost:"+port,
		)
		cmd.WaitDelay = time.Second * 3

		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		err := cmd.Run()
		if err != nil {
			log.Panic(err)
		}

		defer func() {
			cmd = exec.Command("docker", "rm", "-f", containerName)
			err = cmd.Run()
			if err != nil {
				log.Panic(err)
			}
		}()

		os.Setenv("KAFKA_HOST", "localhost:"+port)
		os.Setenv("CREATE_HEALTHCHECK_SCRIPT", healthCheckFilename)
		defer os.Unsetenv("KAFKA_HOST")
		defer os.Unsetenv("CREATE_HEALTHCHECK_SCRIPT")

		err = initKafka()

		assert.NoError(t, err)

		info, err := os.Stat(healthCheckFilename)
		assert.NoError(t, err)
		assert.Equal(t, info.Mode().String(), "-rwxr-xr-x")

		healthCheckFileContent, err := os.ReadFile(healthCheckFilename)
		assert.NoError(t, err)
		assert.Equal(t, expectedHealthCheckScriptContent, string(healthCheckFileContent))
		fmt.Println("success")

		cmd = exec.Command("docker", "exec", containerName, "rpk", "topic", "list")
		outputBytes, err := cmd.Output()
		assert.NoError(t, err)

		// `rpk topic list` prints a table: header line, then "NAME PARTITIONS REPLICAS" rows
		var existsTopics []string
		for _, line := range strings.Split(strings.TrimSpace(string(outputBytes)), "\n")[1:] {
			if fields := strings.Fields(line); len(fields) > 0 {
				existsTopics = append(existsTopics, fields[0])
			}
		}
		fmt.Println(existsTopics)

		assert.Equal(t, len(events.GetTopics()), len(existsTopics))
		for _, topicName := range events.GetTopics() {
			assert.Contains(t, existsTopics, topicName)
		}

		// run again to check that it doesn't fail
		err = initKafka()
		assert.NoError(t, err)
	})

	t.Run("kafka is not running", func(t *testing.T) {
		origStder := os.Stderr
		_, w, _ := os.Pipe()
		os.Stderr = w
		defer func() {
			os.Stderr = origStder
		}()

		origConnectRetryInterval := connectRetryInterval
		connectRetryInterval = time.Millisecond * 10
		defer func() {
			connectRetryInterval = origConnectRetryInterval
		}()

		os.Setenv("KAFKA_HOST", "localhost:33388")
		defer os.Unsetenv("KAFKA_HOST")

		err := initKafka()
		assert.Error(t, err)
	})
}
