package main

import (
	"context"
	"database/sql"
	"github.com/VictoriaMetrics/fastcache"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsConfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/filestorage"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/kafkaconsumer"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	_ "github.com/nakagami/firebirdsql"
	"github.com/segmentio/kafka-go"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

const ExitCodeMainError = 1

var defaultPollInterval = time.Second * 3
var defaultForcePollInterval = time.Minute * 30

// runApp runs the event loop until ctx is done or one of its loops stops, then closes the Kafka clients
// and the connections to the DB. It logs to out, from the level of LOG_LEVEL.
func runApp(ctx context.Context, out io.Writer) error {
	var awsCfg aws.Config
	var primaryDekanatDbPool [ConnectionPoolSize]*sql.DB

	envFilename := ""
	if _, err := os.Stat(".env"); err == nil {
		envFilename = ".env"
	}
	appConfig, err := loadConfig(envFilename)

	victoriametricsinit.InitMetrics("realtime-importer")

	if err != nil {
		return err
	}
	log := logging.New(out, appConfig.logLevel)

	awsCfg, err = awsConfig.LoadDefaultConfig(context.Background())
	if err != nil {
		return err
	}

	startTime := time.Now()
	primaryDekanatDbPool, err = createConnectionPool(&appConfig)
	defer closeConnectionPool(primaryDekanatDbPool)
	took := time.Since(startTime).Round(time.Millisecond).String()
	if err != nil {
		log.Error("connection to the primary Dekanat DB failed", "took", took, "error", err)
		return err
	}
	log.Info("connected to the primary Dekanat DB", "took", took)

	eventLoop := MakeEventLoop(log, &primaryDekanatDbPool, &appConfig, awsCfg)
	defer eventLoop.close()
	return eventLoop.execute(ctx)
}

// MakeEventLoop makes the event loop and its components; each logs to log, as the component that the
// supervisor runs it as.
func MakeEventLoop(log *slog.Logger, dbPool *[ConnectionPoolSize]*sql.DB, appConfig *Config, awsCfg aws.Config) *EventLoop {
	client := sqs.NewFromConfig(awsCfg)
	deleter := &EventDeleter{
		log:         log.With("component", "deleter"),
		client:      client,
		sqsQueueUrl: &appConfig.sqsQueueUrl,
	}

	fetcher := &eventFetcher{
		log:         log.With("component", "fetcher"),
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
		log: log.With("component", "current year watcher"),
		reader: kafkaconsumer.NewReader(
			kafkaconsumer.Connection{
				Host:     appConfig.kafkaHost,
				Timeout:  appConfig.kafkaTimeout,
				Attempts: appConfig.kafkaAttempts,
			},
			"realtime-importer", events.MetaEventsTopic,
		),
		storage: &filestorage.Storage{
			File: filepath.Join(appConfig.storageDir, "current-year.bin"),
		},
	}

	editScoresLessonId := &MaxLessonId{}

	createdLessonsImporter := &CreatedLessonsImporter{
		log:   log.With("component", "created lessons importer"),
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
		log:         log.With("component", "edited lessons importer"),
		db:          dbPool[1],
		cache:       fastcache.New(1),
		writer:      lessonsWriter,
		currentYear: currentYearWatcher,
	}

	updatedScoresImporter := &UpdatedScoresImporter{
		log:   log.With("component", "updated scores importer"),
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
		log:         log.With("component", "deleted scores importer"),
		db:          dbPool[3],
		cache:       fastcache.New(1),
		writer:      scoresWriter,
		currentYear: currentYearWatcher,
	}

	eventLoop := EventLoop{
		log:                    log,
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

// handleExitError logs the error that runApp returned, as a record of its own, and returns the exit code.
func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		logging.New(errStream, slog.LevelDebug).Error("service failed", "error", err)
		return ExitCodeMainError
	}

	return 0
}
