package writer

import (
	"context"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
	"io"
	"time"
)

// ConsumerGroup of the readers, that of the former storage-writer service: keep it, the offsets
// committed in it say which events are written. A new group would write all of Kafka again.
const ConsumerGroup = "storage-writer"

type Config struct {
	KafkaHost     string
	KafkaTimeout  time.Duration
	KafkaAttempts int
}

// Run writes the scores, lessons, disciplines and meta events of Kafka to Redis, and the score
// changes to the scores changes feed, until ctx is done. Then it asks Redis for a background save.
// It first queues the changes that the outbox still holds; it returns the error if it cannot read it.
func Run(ctx context.Context, out io.Writer, config Config, redisClient *redis.Client) error {
	feedWriter := &kafka.Writer{
		Addr:        kafka.TCP(config.KafkaHost),
		Topic:       events.ScoresChangesFeedTopic,
		Balancer:    &kafka.Murmur2Balancer{},
		Compression: events.WriterCompression,
	}
	defer feedWriter.Close()

	scoresChangesFeedWriter := NewScoresChangesFeedWriter(out, feedWriter, newLessonExistChecker(redisClient), redisClient)
	// before any connector starts: they queue the changes they write, restore those written before
	if err := scoresChangesFeedWriter.restore(ctx); err != nil {
		return err
	}

	// the readers are closed before the feed writer (deferred after it): they leave the consumer group
	var readers []*kafka.Reader
	defer func() {
		for _, reader := range readers {
			_ = reader.Close()
		}
	}()
	openReader := func(topic string) *kafka.Reader {
		reader := newReader(config, topic)
		readers = append(readers, reader)
		return reader
	}

	// Each connector gets its own writer: KafkaToRedisConnector.execute calls writer.setRedis from the
	// connector goroutine, so a writer shared by two connectors would be written concurrently (data race).
	connectorsPool := [ConnectorPoolSize]ConnectorInterface{
		&KafkaToRedisConnector{
			out:    out,
			redis:  redisClient,
			writer: &ScoreWriter{scoresChangesFeedWriter: scoresChangesFeedWriter},
			reader: openReader(events.RawScoresTopic),
		},
		&KafkaToRedisConnector{
			out:    out,
			redis:  redisClient,
			writer: &ScoreWriter{scoresChangesFeedWriter: scoresChangesFeedWriter},
			reader: openReader(events.RawScoresTopic),
		},
		&KafkaToRedisConnector{
			out:    out,
			redis:  redisClient,
			writer: &LessonWriter{},
			reader: openReader(events.RawLessonsTopic),
		},
		&KafkaToRedisConnector{
			out:    out,
			redis:  redisClient,
			writer: &LessonWriter{},
			reader: openReader(events.RawLessonsTopic),
		},
		&KafkaToRedisConnector{
			out:    out,
			redis:  redisClient,
			writer: &DisciplineWriter{},
			reader: openReader(events.DisciplinesTopic),
		},
		&KafkaToRedisMetaEventsConnector{
			out:   out,
			redis: redisClient,
			currentYearWriter: &YearChangeWriter{
				out:                  out,
				isValidEducationYear: isValidEducationYear,
			},
			lessonTypesListWriter: &LessonTypesListWriter{},
			reader:                openReader(events.MetaEventsTopic),
		},
	}

	defer redisClient.BgSave(context.Background())

	eventLoop := EventLoop{
		out:                     out,
		connectorsPool:          connectorsPool,
		scoresChangesFeedWriter: scoresChangesFeedWriter,
	}
	eventLoop.execute(ctx)

	return nil
}

func newReader(config Config, topic string) *kafka.Reader {
	return kafka.NewReader(
		kafka.ReaderConfig{
			Brokers:     []string{config.KafkaHost},
			GroupID:     ConsumerGroup,
			Topic:       topic,
			MinBytes:    10,
			MaxBytes:    10e3,
			MaxWait:     time.Second,
			MaxAttempts: config.KafkaAttempts,
			Dialer: &kafka.Dialer{
				Timeout:   config.KafkaTimeout,
				DualStack: kafka.DefaultDialer.DualStack,
			},
		},
	)
}
