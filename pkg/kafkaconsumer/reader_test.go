package kafkaconsumer

import (
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
)

var testConnection = Connection{Host: "localhost:49099", Timeout: 7 * time.Second, Attempts: 2}

func TestNewReaderConfig(t *testing.T) {
	config := NewReaderConfig(testConnection, "test-group", "test_topic")

	assert.Equal(t, []string{"localhost:49099"}, config.Brokers)
	assert.Equal(t, "test-group", config.GroupID)
	assert.Equal(t, "test_topic", config.Topic)
	assert.Equal(t, 10, config.MinBytes)
	assert.Equal(t, 1000000, config.MaxBytes)
	assert.Equal(t, time.Second, config.MaxWait)
	assert.Equal(t, 2, config.MaxAttempts)
	assert.Equal(t, 7*time.Second, config.Dialer.Timeout)
	assert.Equal(t, kafka.DefaultDialer.DualStack, config.Dialer.DualStack)
}

func TestNewReader(t *testing.T) {
	reader := NewReader(testConnection, "test-group", "test_topic")
	defer reader.Close()

	assert.Equal(t, NewReaderConfig(testConnection, "test-group", "test_topic").MaxBytes, reader.Config().MaxBytes)
	assert.Equal(t, "test-group", reader.Config().GroupID)
	assert.Equal(t, "test_topic", reader.Config().Topic)
	assert.Equal(t, 7*time.Second, reader.Config().Dialer.Timeout)
}
