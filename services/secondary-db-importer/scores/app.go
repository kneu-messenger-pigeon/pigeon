package scores

import (
	"context"
	"database/sql"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"log/slog"
	"time"
)

// ConsumerGroup of the meta events reader: keep it, the offsets committed in it say which events are processed.
const ConsumerGroup = "secondary-db-scores-importer"

const dateFormat = "2006-01-02 15:04:05"

type ImporterInterface interface {
	execute(ctx context.Context, startDatetime time.Time, endDatetime time.Time, year int) error
}

// Run imports, for each SecondaryDbLessonProcessedEvent, the scores of its date range to the raw scores topic
// with workerPoolSize workers, then sends SecondaryDbScoreProcessedEvent, until ctx is done.
// A failed import is retried. The end of ctx stops an import, and its event is imported again after the restart.
func Run(
	ctx context.Context, log *slog.Logger, db *sql.DB, reader events.ReaderInterface,
	rawScoresWriter events.WriterInterface, metaEventsWriter events.WriterInterface, workerPoolSize int,
) error {
	return EventLoop{
		log:    log,
		reader: reader,
		importer: &ScoresImporter{
			log:            log,
			db:             db,
			writer:         rawScoresWriter,
			chunkInterval:  time.Hour * 8,
			workerPoolSize: workerPoolSize,
			writeThreshold: 500,
		},
		metaEventbus: &MetaEventbus{
			writer: metaEventsWriter,
		},
	}.execute(ctx)
}
