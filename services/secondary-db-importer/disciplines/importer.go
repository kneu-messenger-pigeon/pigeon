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
	execute(startDatetime time.Time, endDatetime time.Time, year int) error
}

type Importer struct {
	log            *slog.Logger
	db             *sql.DB
	writer         events.WriterInterface
	writeThreshold int
}

func (importer Importer) execute(startDatetime time.Time, endDatetime time.Time, year int) (err error) {
	startedAt := time.Now()
	if err = importer.db.Ping(); err != nil {
		return
	}

	rows, err := importer.db.Query(
		`SELECT T_PD_CMS.ID, TPR_COLL.PREDMET FROM T_PD_CMS 
        INNER JOIN TPR_COLL ON T_PD_CMS.PREDM_ID = TPR_COLL.ID 
		WHERE T_PD_CMS.REGDATE BETWEEN ? AND ?`,
		startDatetime.Format(dateFormat),
		endDatetime.Format(dateFormat),
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	var messages []kafka.Message
	var nextErr error
	writeMessages := func(threshold int) bool {
		if len(messages) != 0 && len(messages) >= threshold {
			nextErr = importer.writer.WriteMessages(context.Background(), messages...)
			messages = []kafka.Message{}
			if err == nil && nextErr != nil {
				err = nextErr
			}
		}
		return err == nil
	}

	var event events.DisciplineEvent
	i := 0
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
	writeMessages(0)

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
