package kafkaconsumer

import (
	"time"

	"github.com/segmentio/kafka-go"
)

// Connection is how a service reaches Kafka: the KAFKA_HOST, KAFKA_TIMEOUT and KAFKA_ATTEMPTS of its config.
type Connection struct {
	Host string
	// Timeout of a dial to the broker.
	Timeout time.Duration
	// Attempts is the MaxAttempts of a reader: 0 means the 3 of kafka-go.
	Attempts int
}

// NewReaderConfig returns the config of a reader of topic in the consumer group groupID, the same for all
// the consumers. A reader with no group reads partition 0 of topic.
func NewReaderConfig(connection Connection, groupID string, topic string) kafka.ReaderConfig {
	return kafka.ReaderConfig{
		Brokers:     []string{connection.Host},
		GroupID:     groupID,
		Topic:       topic,
		MinBytes:    10,
		MaxBytes:    10e3,
		MaxWait:     time.Second,
		MaxAttempts: connection.Attempts,
		Dialer: &kafka.Dialer{
			Timeout:   connection.Timeout,
			DualStack: kafka.DefaultDialer.DualStack,
		},
	}
}

// NewReader makes a reader of topic in the consumer group groupID, configured by NewReaderConfig.
func NewReader(connection Connection, groupID string, topic string) *kafka.Reader {
	return kafka.NewReader(NewReaderConfig(connection, groupID, topic))
}
