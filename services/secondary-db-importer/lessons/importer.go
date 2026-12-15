package lessons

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

const LessonQuery = `SELECT ID, NUM_PREDM, DATEZAN, NUM_VARZAN, HALF,
    (case FSTATUS when 0 then 1 else 0 end) as isDeleted
FROM T_PRJURN WHERE REGDATE BETWEEN ? AND ? ORDER BY ID DESC`

const LessonTypesQuery = `SELECT ID, SHIRTNAME, LONGNAME FROM T_VARZAN`

const AdditionalDateRangeInDays = 2

type ImporterInterface interface {
	execute(startDatetime time.Time, endDatetime time.Time, year int) error
	importLessonTypes() ([]events.LessonType, error)
}

type LessonsImporter struct {
	log            *slog.Logger
	db             *sql.DB
	writer         events.WriterInterface
	writeThreshold int
}

func (importer *LessonsImporter) execute(startDatetime time.Time, endDatetime time.Time, year int) (err error) {
	if err = importer.db.Ping(); err != nil {
		return
	}

	startDatetime = time.Date(
		startDatetime.Year(), startDatetime.Month(), startDatetime.Day()-AdditionalDateRangeInDays,
		0, 0, 0, 0, startDatetime.Location(),
	)

	startedAt := time.Now()
	rows, err := importer.db.Query(
		LessonQuery,
		startDatetime.Format(dateFormat),
		endDatetime.Format(dateFormat),
	)
	if err != nil {
		return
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

	var event events.LessonEvent
	i := 0
	for rows.Next() && writeMessages(importer.writeThreshold) {
		i++
		err = rows.Scan(&event.Id, &event.DisciplineId, &event.Date, &event.TypeId, &event.Semester, &event.IsDeleted)
		if err == nil {
			event.Year = year
			payload, _ := json.Marshal(event)
			messages = append(messages, kafka.Message{
				Key:   []byte(events.LessonEventName),
				Value: payload,
			})
		}
	}
	writeMessages(0)

	took := time.Since(startedAt).Round(time.Millisecond).String()
	if err != nil {
		// the consumer logs what it does with the error: this record tells how far the import went
		importer.log.Warn("import failed", "lessons", i, "took", took, "error", err)
	} else {
		importer.log.Info("import finished", "lessons", i, "took", took)
	}

	return
}

func (importer *LessonsImporter) importLessonTypes() (list []events.LessonType, err error) {
	rows, err := importer.db.Query(LessonTypesQuery)
	if rows != nil {
		defer rows.Close()
	}

	var lessonType events.LessonType
	for err == nil && rows.Next() {
		err = rows.Scan(&lessonType.Id, &lessonType.ShortName, &lessonType.LongName)
		lessonType.ShortName = cleanName(lessonType.ShortName)
		lessonType.LongName = cleanName(lessonType.LongName)
		list = append(list, lessonType)
	}
	return
}

// cleanName removes "|" (it is not expected in names and breaks messages markup) and normalizes spaces
func cleanName(name string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(name, "|", " ")), " ")
}
