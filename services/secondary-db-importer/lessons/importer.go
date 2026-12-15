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
	execute(ctx context.Context, startDatetime time.Time, endDatetime time.Time, year int) error
	importLessonTypes(ctx context.Context) ([]events.LessonType, error)
}

type LessonsImporter struct {
	log            *slog.Logger
	db             *sql.DB
	writer         events.WriterInterface
	writeThreshold int
}

// execute imports the lessons of the range, from AdditionalDateRangeInDays days before its start, until ctx is done.
// It returns ctx.Err() when ctx stops the import.
func (importer *LessonsImporter) execute(
	ctx context.Context, startDatetime time.Time, endDatetime time.Time, year int,
) (err error) {
	if err = importer.db.PingContext(ctx); err != nil {
		return
	}

	startDatetime = time.Date(
		startDatetime.Year(), startDatetime.Month(), startDatetime.Day()-AdditionalDateRangeInDays,
		0, 0, 0, 0, startDatetime.Location(),
	)

	startedAt := time.Now()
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
		importer.log.Debug("import cancelled", "lessons", i, "took", took, "error", err)
		err = ctx.Err()
		return true
	}

	rows, err := importer.db.QueryContext(ctx,
		LessonQuery,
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

	var event events.LessonEvent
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
		importer.log.Warn("import failed", "lessons", i, "took", took, "error", err)
	} else {
		importer.log.Info("import finished", "lessons", i, "took", took)
	}

	return
}

// importLessonTypes reads the lesson types, until ctx is done. It returns ctx.Err() when ctx stops it, as execute does.
func (importer *LessonsImporter) importLessonTypes(ctx context.Context) (list []events.LessonType, err error) {
	rows, err := importer.db.QueryContext(ctx, LessonTypesQuery)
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
	// a list cut by a read error, or by the end of ctx, is not to send
	if err == nil {
		err = rows.Err()
	}
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return
}

// cleanName removes "|" (it is not expected in names and breaks messages markup) and normalizes spaces
func cleanName(name string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(name, "|", " ")), " ")
}
