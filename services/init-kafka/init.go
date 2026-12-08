package main

import (
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"os"
	"time"
)

var connectRetryInterval = time.Second * 2

func initKafka() error {
	startTimeout, _ := time.ParseDuration(os.Getenv("START_TIMEOUT"))
	fmt.Println("Start timeout: " + startTimeout.String())
	time.Sleep(startTimeout)

	kafkaHost := os.Getenv("KAFKA_HOST")
	fmt.Println("Kafka host: " + kafkaHost)

	conn, err := waitStartKafka(kafkaHost)

	var partitions []kafka.Partition
	existsTopics := map[string]bool{}

	if err == nil {
		defer conn.Close()

		partitions, err = conn.ReadPartitions()
		for _, p := range partitions {
			existsTopics[p.Topic] = true
		}
	}

	if err == nil {
		createTopicsConfigs := make([]kafka.TopicConfig, 0, events.TopicsCount)
		for _, topicName := range events.GetTopics() {
			if existsTopics[topicName] {
				fmt.Println("Topic exist: " + topicName)

			} else {
				createTopicsConfigs = append(createTopicsConfigs, kafka.TopicConfig{
					Topic:             topicName,
					NumPartitions:     events.GetPartitionsByTopicName(topicName),
					ReplicationFactor: 1,
				})

				_, _ = fmt.Println("Create topic: " + topicName)
			}
		}

		if len(createTopicsConfigs) > 0 {
			err = conn.CreateTopics(createTopicsConfigs...)
			fmt.Println(createTopicsResult(len(createTopicsConfigs), err))
		}
	}

	finishTimeout, _ := time.ParseDuration(os.Getenv("FINISH_TIMEOUT"))
	fmt.Println("Finish timeout: " + finishTimeout.String())
	time.Sleep(finishTimeout)

	return err
}

func waitStartKafka(kafkaHost string) (conn *kafka.Conn, err error) {
	for i := 1; i <= 10; i++ {
		conn, err = kafka.Dial("tcp", kafkaHost)
		if err != nil {
			fmt.Printf("kafka.Dial error: %v\n", err)
		}

		if err == nil {
			if _, err = conn.ApiVersions(); err != nil {
				fmt.Printf("apiVerions get error: %v\n", err)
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

// createTopicsResult is the line that reports the creation of count topics. Loki takes the level of
// a line from its text: only a failure may say "error".
func createTopicsResult(count int, err error) string {
	if err != nil {
		return fmt.Sprintf("Create topics error: %v", err)
	}
	return fmt.Sprintf("Created %d topics", count)
}
