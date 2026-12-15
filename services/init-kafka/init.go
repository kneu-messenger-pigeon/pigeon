package main

import (
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"log/slog"
	"os"
	"time"
)

var connectRetryInterval = time.Second * 2

// apiVersionsTimeout bounds the ApiVersions request of each attempt to connect: a broker or a proxy that accepts
// the connection and never answers would otherwise keep init-kafka waiting for good.
var apiVersionsTimeout = time.Second * 10

// readPartitionsTimeout bounds the Metadata request that reads the topics, which follows on the same connection: a
// broker that stops answering after the connect would otherwise keep init-kafka waiting for good. The broker answers
// it from memory, as ApiVersions, so it has the same 10 seconds.
var readPartitionsTimeout = time.Second * 10

// createTopicsTimeout bounds the CreateTopics request of all the missing topics, which waits for the broker to create
// them: 30 seconds, the default request.timeout.ms of the Kafka clients. kafka-go sends the broker this deadline, less
// a second, as the timeout of the request: a creation that takes longer is an error of the broker within the deadline.
var createTopicsTimeout = time.Second * 30

// initKafka creates the topics of events.GetTopics that Kafka does not have yet, and logs to log what it does.
func initKafka(log *slog.Logger) error {
	startTimeout, _ := time.ParseDuration(os.Getenv("START_TIMEOUT"))
	kafkaHost := os.Getenv("KAFKA_HOST")
	log.Info("started", "start_timeout", startTimeout.String(), "kafka_host", kafkaHost)
	time.Sleep(startTimeout)

	conn, err := waitStartKafka(log, kafkaHost)

	var partitions []kafka.Partition
	existsTopics := map[string]bool{}

	if err == nil {
		defer conn.Close()

		// SetDeadline of kafka.Conn only stores the deadline, and returns no error
		_ = conn.SetDeadline(time.Now().Add(readPartitionsTimeout))
		partitions, err = conn.ReadPartitions()
		for _, p := range partitions {
			existsTopics[p.Topic] = true
		}
	}

	if err == nil {
		createTopicsConfigs := make([]kafka.TopicConfig, 0, events.TopicsCount)
		for _, topicName := range events.GetTopics() {
			if existsTopics[topicName] {
				log.Debug("topic exists", "topic", topicName)

			} else {
				createTopicsConfigs = append(createTopicsConfigs, kafka.TopicConfig{
					Topic:             topicName,
					NumPartitions:     events.GetPartitionsByTopicName(topicName),
					ReplicationFactor: 1,
				})

				log.Debug("topic to create", "topic", topicName)
			}
		}

		if len(createTopicsConfigs) > 0 {
			_ = conn.SetDeadline(time.Now().Add(createTopicsTimeout))
			err = conn.CreateTopics(createTopicsConfigs...)
			logCreateTopicsResult(log, len(createTopicsConfigs), err)
		}
	}

	finishTimeout, _ := time.ParseDuration(os.Getenv("FINISH_TIMEOUT"))
	log.Info("finished", "finish_timeout", finishTimeout.String())
	time.Sleep(finishTimeout)

	return err
}

// waitStartKafka connects to Kafka, in 10 attempts: each failed one is a WARN record.
func waitStartKafka(log *slog.Logger, kafkaHost string) (conn *kafka.Conn, err error) {
	for i := 1; i <= 10; i++ {
		conn, err = kafka.Dial("tcp", kafkaHost)
		if err != nil {
			log.Warn("kafka dial failed", "attempt", i, "error", err)
		}

		if err == nil {
			// SetDeadline of kafka.Conn only stores the deadline, and returns no error
			_ = conn.SetDeadline(time.Now().Add(apiVersionsTimeout))
			if _, err = conn.ApiVersions(); err != nil {
				log.Warn("kafka api versions failed", "attempt", i, "error", err)
			} else {
				_ = conn.SetDeadline(time.Time{})
			}
		}

		if err != nil && conn != nil {
			conn.Close()
			conn = nil
		}

		if conn != nil {
			return conn, nil
		}

		time.Sleep(connectRetryInterval)
	}

	return nil, errors.New("kafka is not available")
}

// logCreateTopicsResult logs the creation of count topics: an INFO record, or an ERROR one when it failed.
func logCreateTopicsResult(log *slog.Logger, count int, err error) {
	if err != nil {
		log.Error("topics not created", "count", count, "error", err)
		return
	}
	log.Info("topics created", "count", count)
}
