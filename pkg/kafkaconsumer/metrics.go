package kafkaconsumer

import (
	"fmt"

	"github.com/VictoriaMetrics/metrics"
)

// consumerMetrics are the counters of a consumer, labelled with its name.
type consumerMetrics struct {
	// retries counts the retries of failed messages: one that keeps rising is a message that blocks its partition.
	retries *metrics.Counter
	// skipped counts the messages committed unhandled after a permanent error.
	skipped *metrics.Counter
}

func newConsumerMetrics(name string) consumerMetrics {
	return consumerMetrics{
		retries: metrics.GetOrCreateCounter(fmt.Sprintf(`kafka_consumer_retries_total{consumer=%q}`, name)),
		skipped: metrics.GetOrCreateCounter(fmt.Sprintf(`kafka_consumer_skipped_total{consumer=%q}`, name)),
	}
}
