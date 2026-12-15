package disciplines

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
	"log/slog"
	"strings"
	"time"
)

const dateFormat = "2006-01-02 15:04:05"

type ImporterInterface interface {
	execute(ctx context.Context, startDatetime time.Time, endDatetime time.Time, year int) error
}

type Importer struct {
	log            *slog.Logger
	db             *sql.DB
	writer         events.WriterInterface
	writeThreshold int
}

// execute imports the disciplines of the range, until ctx is done. It returns ctx.Err() when ctx stops the import.
func (importer Importer) execute(
	ctx context.Context, startDatetime time.Time, endDatetime time.Time, year int,
) (err error) {
	startedAt := time.Now()
	if err = importer.db.PingContext(ctx); err != nil {
		return
	}

	i := 0
	// An import that fails once ctx is done is cut, not failed: its error is that of its cancelled query, read or
	// write. It is a DEBUG record "import cancelled", with how far it went, and returns ctx.Err(), whatever the
	// cause of the end of ctx: the consumer then neither retries nor logs the event, and leaves it uncommitted, to
	// import again after the restart.
	cancelled := func() bool {
		if err == nil || ctx.Err() == nil {
			return false
		}
		took := time.Since(startedAt).Round(time.Millisecond).String()
		importer.log.Debug("import cancelled", "disciplines", i, "took", took, "error", err)
		err = ctx.Err()
		return true
	}

	rows, err := importer.db.QueryContext(ctx,
		`SELECT T_PD_CMS.ID, TPR_COLL.PREDMET FROM T_PD_CMS 
        INNER JOIN TPR_COLL ON T_PD_CMS.PREDM_ID = TPR_COLL.ID 
		WHERE T_PD_CMS.REGDATE BETWEEN ? AND ?`,
		startDatetime.Format(dateFormat),
		endDatetime.Format(dateFormat),
	)
	if err != nil {
		// the consumer logs a query that fails; one that ctx cancels is cut
		cancelled()
		return
	}
	defer rows.Close()

	var messages []kafka.Message
	var nextErr error
	writeMessages := func(threshold int) bool {
		if len(messages) != 0 && len(messages) >= threshold {
			// No write once ctx is done: kafka-go sends the messages of a cancelled write all the same.
			if nextErr = ctx.Err(); nextErr == nil {
				nextErr = importer.writer.WriteMessages(ctx, messages...)
			}
			messages = []kafka.Message{}
			if err == nil && nextErr != nil {
				err = nextErr
			}
		}
		return err == nil
	}

	var event events.DisciplineEvent
	for rows.Next() && writeMessages(importer.writeThreshold) {
		i++
		err = rows.Scan(&event.Id, &event.Name)
		if err == nil {
			event.Name = cleanName(event.Name)
			event.Year = year
			payload, _ := json.Marshal(event)
			messages = append(messages, kafka.Message{
				Key:   []byte(events.DisciplineEventName),
				Value: payload,
			})
		}
	}
	// rows.Next is false at the end of the rows and at a read error, the end of ctx included: rows.Err tells them apart
	if err == nil && rows.Err() != nil {
		err = rows.Err()
	}
	writeMessages(0)

	if cancelled() {
		return
	}
	took := time.Since(startedAt).Round(time.Millisecond).String()
	if err != nil {
		// the consumer logs what it does with the error: this record tells how far the import went
		importer.log.Warn("import failed", "disciplines", i, "took", took, "error", err)
	} else {
		importer.log.Info("import finished", "disciplines", i, "took", took)
	}

	return
}

// cleanName removes "|" (it is not expected in names and breaks messages markup) and normalizes spaces
func cleanName(name string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(name, "|", " ")), " ")
}
