package main

import (
	"errors"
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
		containerName := "test-kafka-success"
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
		defer os.Unsetenv("KAFKA_HOST")

		err = initKafka()

		assert.NoError(t, err)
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

func TestCreateTopicsResult(t *testing.T) {
	assert.Equal(t, "Created 6 topics", createTopicsResult(6, nil))
	assert.Equal(t, "Create topics error: broker down", createTopicsResult(6, errors.New("broker down")))
}
