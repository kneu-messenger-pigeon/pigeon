package disciplines

import (
	"context"
	"database/sql"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"log/slog"
)

// ConsumerGroup of the meta events reader: keep it, the offsets committed in it say which events are processed.
const ConsumerGroup = "secondary-db-disciplines-importer"

// Run imports the disciplines of the date range of each SecondaryDbLoadedEvent and CurrentYearEvent
// from the secondary Dekanat DB to the disciplines topic, until ctx is done. A failed import is retried.
// The end of ctx stops an import, and its event is imported again after the restart.
func Run(ctx context.Context, log *slog.Logger, db *sql.DB, reader events.ReaderInterface, disciplinesWriter events.WriterInterface) error {
	return EventLoop{
		log:    log,
		reader: reader,
		importer: &Importer{
			log:            log,
			db:             db,
			writer:         disciplinesWriter,
			writeThreshold: 100,
		},
	}.execute(ctx)
}
