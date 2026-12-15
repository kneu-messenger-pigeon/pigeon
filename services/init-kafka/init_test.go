package main

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
	"log"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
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

		out := &bytes.Buffer{}
		err = initKafka(logging.NewWithoutTime(out))

		assert.NoError(t, err)
		fmt.Println("success")

		// WARN records of the attempts to connect may come between the first record and the topics
		expectedTail := ""
		for _, topicName := range events.GetTopics() {
			expectedTail += `{"level":"DEBUG","msg":"topic to create","topic":"` + topicName + `"}` + "\n"
		}
		expectedTail += fmt.Sprintf(`{"level":"INFO","msg":"topics created","count":%d}`+"\n", len(events.GetTopics()))
		expectedTail += `{"level":"INFO","msg":"finished","finish_timeout":"0s"}` + "\n"
		assert.True(t, strings.HasPrefix(out.String(), `{"level":"INFO","msg":"started","start_timeout":"0s","kafka_host":"localhost:`+port+`"}`+"\n"), out.String())
		assert.True(t, strings.HasSuffix(out.String(), expectedTail), out.String())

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
		out.Reset()
		err = initKafka(logging.NewWithoutTime(out))
		assert.NoError(t, err)

		expectedTail = ""
		for _, topicName := range events.GetTopics() {
			expectedTail += `{"level":"DEBUG","msg":"topic exists","topic":"` + topicName + `"}` + "\n"
		}
		expectedTail += `{"level":"INFO","msg":"finished","finish_timeout":"0s"}` + "\n"
		assert.True(t, strings.HasSuffix(out.String(), expectedTail), out.String())
		assert.NotContains(t, out.String(), `"msg":"topics created"`)
	})

	t.Run("kafka is not running", func(t *testing.T) {
		stderr := captureStderr(t)

		origConnectRetryInterval := connectRetryInterval
		connectRetryInterval = time.Millisecond * 10
		defer func() {
			connectRetryInterval = origConnectRetryInterval
		}()

		os.Setenv("KAFKA_HOST", "localhost:33388")
		defer os.Unsetenv("KAFKA_HOST")
		t.Setenv("START_TIMEOUT", "1ms")
		t.Setenv("FINISH_TIMEOUT", "2ms")

		out := &bytes.Buffer{}
		err := initKafka(logging.NewWithoutTime(out))
		assert.EqualError(t, err, "kafka is not available")

		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if assert.Len(t, lines, 12, out.String()) {
			assert.Equal(t, `{"level":"INFO","msg":"started","start_timeout":"1ms","kafka_host":"localhost:33388"}`, lines[0])
			for attempt := 1; attempt <= 10; attempt++ {
				assert.Regexp(t,
					fmt.Sprintf(`^\{"level":"WARN","msg":"kafka dial failed","attempt":%d,"error":"[^"]*connection refused[^"]*"\}$`, attempt),
					lines[attempt],
				)
			}
			assert.Equal(t, `{"level":"INFO","msg":"finished","finish_timeout":"2ms"}`, lines[11])
		}
		// the error is returned, for main() to log it: initKafka writes nothing on stderr
		assert.Empty(t, stderr())
	})

	t.Run("kafka does not answer", func(t *testing.T) {
		// a server that accepts each connection and closes it: kafka.Dial, a TCP connect only, succeeds, and the
		// ApiVersions request that follows fails
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return // closed
				}
				_ = conn.Close()
			}
		}()

		origConnectRetryInterval := connectRetryInterval
		connectRetryInterval = time.Millisecond * 10
		defer func() {
			connectRetryInterval = origConnectRetryInterval
		}()

		kafkaHost := listener.Addr().String()
		t.Setenv("KAFKA_HOST", kafkaHost)
		t.Setenv("START_TIMEOUT", "1ms")
		t.Setenv("FINISH_TIMEOUT", "2ms")

		out := &bytes.Buffer{}
		err = initKafka(logging.NewWithoutTime(out))
		assert.EqualError(t, err, "kafka is not available")

		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if assert.Len(t, lines, 12, out.String()) {
			assert.Equal(t, `{"level":"INFO","msg":"started","start_timeout":"1ms","kafka_host":"`+kafkaHost+`"}`, lines[0])
			for attempt := 1; attempt <= 10; attempt++ {
				assert.Regexp(t,
					fmt.Sprintf(`^\{"level":"WARN","msg":"kafka api versions failed","attempt":%d,"error":"[^"]+"\}$`, attempt),
					lines[attempt],
				)
			}
			assert.Equal(t, `{"level":"INFO","msg":"finished","finish_timeout":"2ms"}`, lines[11])
		}
	})

	t.Run("kafka hangs", func(t *testing.T) {
		// a server that accepts each connection and never answers: without the deadline of ApiVersions, the first
		// attempt would wait for good
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		var held []net.Conn
		var heldMutex sync.Mutex
		defer func() {
			heldMutex.Lock()
			defer heldMutex.Unlock()
			for _, conn := range held {
				_ = conn.Close()
			}
		}()
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return // closed
				}
				heldMutex.Lock()
				held = append(held, conn)
				heldMutex.Unlock()
			}
		}()

		origConnectRetryInterval, origApiVersionsTimeout := connectRetryInterval, apiVersionsTimeout
		connectRetryInterval, apiVersionsTimeout = time.Millisecond*10, time.Millisecond*20
		defer func() {
			connectRetryInterval, apiVersionsTimeout = origConnectRetryInterval, origApiVersionsTimeout
		}()

		kafkaHost := listener.Addr().String()
		t.Setenv("KAFKA_HOST", kafkaHost)
		t.Setenv("START_TIMEOUT", "1ms")
		t.Setenv("FINISH_TIMEOUT", "2ms")

		out := &bytes.Buffer{}
		err = initKafka(logging.NewWithoutTime(out))
		assert.EqualError(t, err, "kafka is not available")

		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if assert.Len(t, lines, 12, out.String()) {
			for attempt := 1; attempt <= 10; attempt++ {
				assert.Regexp(t,
					fmt.Sprintf(`^\{"level":"WARN","msg":"kafka api versions failed","attempt":%d,"error":"[^"]*timeout[^"]*"\}$`, attempt),
					lines[attempt],
				)
			}
		}
	})
}

// captureStderr makes a file os.Stderr until the test ends, and returns a function that reads what was written
// to it.
func captureStderr(t *testing.T) func() string {
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = file
	t.Cleanup(func() {
		os.Stderr = origStderr
		_ = file.Close()
	})
	return func() string {
		content, err := os.ReadFile(file.Name())
		assert.NoError(t, err)
		return string(content)
	}
}

func TestLogCreateTopicsResult(t *testing.T) {
	out := &bytes.Buffer{}
	log := logging.NewWithoutTime(out)

	logCreateTopicsResult(log, 6, nil)
	assert.Equal(t, `{"level":"INFO","msg":"topics created","count":6}`+"\n", out.String())

	out.Reset()
	logCreateTopicsResult(log, 6, errors.New("broker down"))
	assert.Equal(t, `{"level":"ERROR","msg":"topics not created","count":6,"error":"broker down"}`+"\n", out.String())
}
