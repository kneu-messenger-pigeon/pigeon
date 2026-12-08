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
//
// A fetch takes up to 1 MB of a partition, the default of kafka-go: 10 KB, as before, took a few dozen
// events of an import of the DB copy a round trip. It waits for 10 bytes, or a second at most.
func NewReaderConfig(connection Connection, groupID string, topic string) kafka.ReaderConfig {
	return kafka.ReaderConfig{
		Brokers:     []string{connection.Host},
		GroupID:     groupID,
		Topic:       topic,
		MinBytes:    10,
		MaxBytes:    1e6,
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
