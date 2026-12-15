package watcher

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/filestorage"
	"log/slog"
	"time"
)

// Config of the watcher; the main package loads it from the environment.
type Config struct {
	// StorageFile keeps the last state of the secondary Dekanat DB between restarts.
	StorageFile       string
	PauseAfterSuccess time.Duration
	PauseAfterError   time.Duration
	// ErrorCountToBreak is the number of failed checks in a row after which Run returns TooManyError.
	ErrorCountToBreak int
}

// Watcher polls the secondary Dekanat DB and sends CurrentYearEvent and SecondaryDbLoadedEvent
// to the meta events topic when a new copy of the DB is loaded.
type Watcher struct {
	log      *slog.Logger
	config   Config
	db       *sql.DB
	storage  *filestorage.Storage
	eventbus *MetaEventbus
}

// New checks that the storage file can be read and makes the watcher.
func New(log *slog.Logger, config Config, db *sql.DB, metaEventsWriter events.WriterInterface) (*Watcher, error) {
	storage := &filestorage.Storage{
		File: config.StorageFile,
	}

	_, err := storage.Get()
	if err != nil {
		return nil, fmt.Errorf("Failed to load storage file %s - %w", config.StorageFile, err)
	}

	return &Watcher{
		log:     log,
		config:  config,
		db:      db,
		storage: storage,
		eventbus: &MetaEventbus{
			log:    log,
			writer: metaEventsWriter,
		},
	}, nil
}

// Run checks the DB until ctx is done (it then returns nil) or until too many checks in a row failed.
func (watcher *Watcher) Run(ctx context.Context) error {
	return runMainLoop(ctx, watcher.config, watcher.log, func() error {
		return checkDekanatDb(watcher.db, watcher.storage, watcher.eventbus)
	})
}
