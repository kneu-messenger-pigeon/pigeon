package main

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/VictoriaMetrics/fastcache"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsConfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/filestorage"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	_ "github.com/nakagami/firebirdsql"
	"github.com/segmentio/kafka-go"
	"io"
	"os"
	"path/filepath"
	"time"
)

const ExitCodeMainError = 1

var defaultPollInterval = time.Second * 3
var defaultForcePollInterval = time.Minute * 30

// runApp runs the event loop until ctx is done or one of its loops stops, then closes the Kafka clients
// and the connections to the DB.
func runApp(ctx context.Context, out io.Writer) error {
	var awsCfg aws.Config
	var primaryDekanatDbPool [ConnectionPoolSize]*sql.DB

	envFilename := ""
	if _, err := os.Stat(".env"); err == nil {
		envFilename = ".env"
	}
	appConfig, err := loadConfig(envFilename)

	victoriametricsinit.InitMetrics("realtime-importer")

	if err == nil {
		awsCfg, err = awsConfig.LoadDefaultConfig(context.Background())
	}

	if err == nil {
		fmt.Fprintf(out, "[%s] Open connections to primary dekanat DB...", t())
		startTime := time.Now()
		primaryDekanatDbPool, err = createConnectionPool(&appConfig)
		defer closeConnectionPool(primaryDekanatDbPool)
		if err == nil {
			fmt.Fprintf(out, "done in %d ms \n", time.Since(startTime).Milliseconds())
		} else {
			fmt.Fprintf(out, "error after %d ms: %v \n", time.Since(startTime).Milliseconds(), err)
		}
	}

	if err != nil {
		return err
	}
	eventLoop := MakeEventLoop(out, &primaryDekanatDbPool, &appConfig, awsCfg)
	defer eventLoop.close()
	return eventLoop.execute(ctx)
}

func MakeEventLoop(out io.Writer, dbPool *[ConnectionPoolSize]*sql.DB, appConfig *Config, awsCfg aws.Config) *EventLoop {
	client := sqs.NewFromConfig(awsCfg)
	deleter := &EventDeleter{
		out:         out,
		client:      client,
		sqsQueueUrl: &appConfig.sqsQueueUrl,
	}

	fetcher := &eventFetcher{
		out:         out,
		client:      client,
		sqsQueueUrl: &appConfig.sqsQueueUrl,
		deleter:     deleter,
		countCache:  NewCountCache(1),
	}

	lessonsWriter := &kafka.Writer{
		Addr:        kafka.TCP(appConfig.kafkaHost),
		Topic:       events.RawLessonsTopic,
		Balancer:    &kafka.LeastBytes{},
		Compression: events.WriterCompression,
	}

	scoresWriter := &kafka.Writer{
		Addr:        kafka.TCP(appConfig.kafkaHost),
		Topic:       events.RawScoresTopic,
		Balancer:    &kafka.LeastBytes{},
		Compression: events.WriterCompression,
	}

	currentYearWatcher := &CurrentYearWatcher{
		out: out,
		reader: kafka.NewReader(
			kafka.ReaderConfig{
				Brokers:     []string{appConfig.kafkaHost},
				GroupID:     "realtime-importer",
				Topic:       events.MetaEventsTopic,
				MinBytes:    10,
				MaxBytes:    10e3,
				MaxWait:     time.Second,
				MaxAttempts: appConfig.kafkaAttempts,
				Dialer: &kafka.Dialer{
					Timeout:   appConfig.kafkaTimeout,
					DualStack: kafka.DefaultDialer.DualStack,
				},
			},
		),
		storage: &filestorage.Storage{
			File: filepath.Join(appConfig.storageDir, "current-year.bin"),
		},
	}

	editScoresLessonId := &MaxLessonId{}

	createdLessonsImporter := &CreatedLessonsImporter{
		out:   out,
		db:    dbPool[0],
		cache: NewTimeCache(1),
		storage: &filestorage.Storage{
			File: filepath.Join(appConfig.storageDir, "created-lessons-state.bin"),
		},
		writer:                lessonsWriter,
		currentYear:           currentYearWatcher,
		editScoresMaxLessonId: editScoresLessonId,
	}

	editedLessonsImporter := &EditedLessonsImporter{
		out:         out,
		db:          dbPool[1],
		cache:       fastcache.New(1),
		writer:      lessonsWriter,
		currentYear: currentYearWatcher,
	}

	updatedScoresImporter := &UpdatedScoresImporter{
		out:   out,
		db:    dbPool[2],
		cache: NewTimeCache(1),
		storage: &filestorage.Storage{
			File: filepath.Join(appConfig.storageDir, "update-scores-state.bin"),
		},
		writer:      scoresWriter,
		currentYear: currentYearWatcher,
		maxLessonId: editScoresLessonId,
	}

	deletedScoresImporter := &DeletedScoresImporter{
		out:         out,
		db:          dbPool[3],
		cache:       fastcache.New(1),
		writer:      scoresWriter,
		currentYear: currentYearWatcher,
	}

	eventLoop := EventLoop{
		out:                    out,
		fetcher:                fetcher,
		deleter:                deleter,
		editedLessonsImporter:  editedLessonsImporter,
		createdLessonsImporter: createdLessonsImporter,
		updatedScoresImporter:  updatedScoresImporter,
		deletedScoresImporter:  deletedScoresImporter,
		currentYearWatcher:     currentYearWatcher,
		// the reader first: it leaves its consumer group, then the writers write what they were given
		kafkaClients: []io.Closer{currentYearWatcher.reader, lessonsWriter, scoresWriter},
	}

	return &eventLoop
}

func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		_, _ = fmt.Fprintln(errStream, err)
	}

	if err != nil {
		return ExitCodeMainError
	}

	return 0
}

func t() string {
	return time.Now().Format("2006-01-02 15:04:05")
}
