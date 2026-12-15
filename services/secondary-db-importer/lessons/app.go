package lessons

import (
	"context"
	"database/sql"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"log/slog"
)

// ConsumerGroup of the meta events reader: keep it, the offsets committed in it say which events are processed.
const ConsumerGroup = "secondary-db-lessons-importer"

const dateFormat = "2006-01-02 15:04:05"

// Run imports, for each SecondaryDbLoadedEvent, the lesson types to the meta events topic and the lessons
// of its date range to the raw lessons topic, then sends SecondaryDbLessonProcessedEvent,
// until ctx is done. A failed import is retried. The end of ctx stops an import, and its event is imported again
// after the restart.
func Run(
	ctx context.Context, log *slog.Logger, db *sql.DB, reader events.ReaderInterface,
	rawLessonsWriter events.WriterInterface, metaEventsWriter events.WriterInterface,
) error {
	return EventLoop{
		log:    log,
		reader: reader,
		importer: &LessonsImporter{
			log:            log,
			db:             db,
			writer:         rawLessonsWriter,
			writeThreshold: 500,
		},
		metaEventbus: &MetaEventbus{
			writer: metaEventsWriter,
		},
	}.execute(ctx)
}
