package main

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/filestorage"
	"github.com/segmentio/kafka-go"
	"log/slog"
	"sync"
	"time"
)

const LessonsCreatedQuery = LessonsSelect + ` WHERE ID > ? ORDER BY ID ASC`

const LessonDefaultLastIdQuery = `SELECT FIRST 1 ID FROM T_PRJURN WHERE REGDATE < ? ORDER BY ID DESC`

const LastLessonIdStorageLength = 8

type CreatedLessonsImporterInterface interface {
	Execute(context context.Context)
	AddEvent(event dekanatevents.LessonCreateEvent)
	GetConfirmed() <-chan dekanatevents.LessonCreateEvent
}

type CreatedLessonsImporter struct {
	log                   *slog.Logger
	db                    *sql.DB
	cache                 *timeCache
	writer                events.WriterInterface
	storage               filestorage.Interface
	currentYear           CurrentYearWatcherInterface
	eventQueue            syncQueue[dekanatevents.LessonCreateEvent]
	confirmed             chan dekanatevents.LessonCreateEvent
	confirmedOnce         sync.Once
	lessonMaxId           uint
	lessonMaxIdChan       chan uint
	editScoresMaxLessonId MaxLessonIdGetterInterface
}

func (importer *CreatedLessonsImporter) Execute(context context.Context) {
	var err error
	nextTick := time.Tick(defaultPollInterval)
	nextRequiredTick := time.Tick(defaultForcePollInterval)

	requiredPoll := true
	for {
		// one snapshot per poll: events added while it runs stay queued for the next poll
		queue := importer.eventQueue.snapshot()
		if requiredPoll || len(queue) != 0 || importer.editScoresMaxLessonId.Get() > importer.getLessonMaxId() {
			requiredPoll = false

			err = importer.pullCreatedLessons()
			if err != nil {
				importer.log.Error("fetch failed", "error", err)
			}
			importer.determineConfirmedEvents(queue)
		}

		select {
		case <-context.Done():
			return

		case <-nextRequiredTick:
			requiredPoll = true
		case <-nextTick:
		}
	}
}

func (importer *CreatedLessonsImporter) AddEvent(event dekanatevents.LessonCreateEvent) {
	if !importer.putIntoConfirmedIfSatisfy(&event) {
		importer.eventQueue.add(event)

		importer.log.Debug("event queued", "event", fmt.Sprintf("%T", event), "discipline_id", event.GetDisciplineId())
	}
}

func (importer *CreatedLessonsImporter) GetConfirmed() <-chan dekanatevents.LessonCreateEvent {
	return importer.confirmedChan()
}

// confirmedChan returns the channel for confirmed events and creates it on first use.
// Execute runs in its own goroutine, while GetConfirmed and AddEvent are called from other ones,
// so the channel is created exactly once under sync.Once: every caller gets the same, non-nil channel.
func (importer *CreatedLessonsImporter) confirmedChan() chan dekanatevents.LessonCreateEvent {
	importer.confirmedOnce.Do(func() {
		importer.confirmed = make(chan dekanatevents.LessonCreateEvent)
	})
	return importer.confirmed
}

// determineConfirmedEvents confirms the satisfied events of the polled snapshot and removes the snapshot
// from the queue. Events added after the snapshot was taken stay queued for the next poll.
func (importer *CreatedLessonsImporter) determineConfirmedEvents(queue []dekanatevents.LessonCreateEvent) {
	for i := range queue {
		importer.putIntoConfirmedIfSatisfy(&queue[i])
	}

	importer.eventQueue.removeHead(len(queue))
}

func (importer *CreatedLessonsImporter) putIntoConfirmedIfSatisfy(event *dekanatevents.LessonCreateEvent) bool {
	if event.Timestamp <= importer.cache.Get(event.GetDisciplineId(), event.IsCustomGroup()) {
		importer.log.Debug("event confirmed", "event", fmt.Sprintf("%T", event), "discipline_id", event.GetDisciplineId())
		importer.confirmedChan() <- *event
		return true
	}
	return false
}

func (importer *CreatedLessonsImporter) pullCreatedLessons() error {
	importer.log.Debug("checking created lessons", "after_lesson_id", importer.getLessonMaxId())
	tx, rows, err := queryRowsInTransaction(importer.db, LessonsCreatedQuery, importer.getLessonMaxId())
	defer closeRowsAndTransaction(rows, tx)
	if err != nil {
		return err
	}

	disciplineUpdatedMap := make(map[uint]time.Time)
	now := time.Now()

	var event events.LessonEvent
	var messages []kafka.Message
	message := kafka.Message{
		Key: []byte(events.LessonEventName),
	}
	newLastId := importer.getLessonMaxId()

	customGroupLessonId := sql.NullInt32{}
	isLessonInCustomGroupCreated := false
	for rows.Next() {
		err = rows.Scan(
			&event.Id, &customGroupLessonId,
			&event.DisciplineId, &event.Date,
			&event.TypeId, &event.Semester, &event.IsDeleted,
		)
		if err != nil {
			importer.log.Error("lesson scan failed", "error", err)
			continue
		}
		event.Year = importer.currentYear.GetYear()
		newLastId = event.Id
		message.Value, _ = json.Marshal(event)
		messages = append(messages, message)
		disciplineUpdatedMap[event.DisciplineId] = now

		if customGroupLessonId.Valid {
			isLessonInCustomGroupCreated = true
		}
	}
	err = nil
	importer.log.Info(
		"import finished",
		"from_lesson_id", importer.getLessonMaxId(), "to_lesson_id", newLastId, "lessons", len(messages),
	)

	if len(messages) != 0 {
		// Kafka gets the lessons before the max lesson id moves past them, in memory and in the state file:
		// a failed or cut write leaves them to the next poll, or to the next start, instead of losing them
		err = importer.writer.WriteMessages(context.Background(), messages...)
		if err == nil {
			err = importer.setLessonMaxId(newLastId)
		}
		if err == nil {
			for disciplineId, updatedAt := range disciplineUpdatedMap {
				importer.cache.Set(disciplineId, false, updatedAt.Unix())
			}

			if isLessonInCustomGroupCreated {
				// we don't receive discipline id in case with custom group.
				// So we need to force confirm all events with empty disciplineId
				importer.cache.Set(0, true, now.Unix())
			}
		}
	}
	return err
}

func (importer *CreatedLessonsImporter) getLessonMaxId() uint {
	if importer.lessonMaxId == 0 {
		storageValue, err := importer.storage.Get()

		if storageValue != nil && len(storageValue) == LastLessonIdStorageLength {
			importer.lessonMaxId = uint(binary.LittleEndian.Uint64(storageValue))

		} else if err == nil {
			// storage not exist or empty
			row := importer.db.QueryRow(LessonDefaultLastIdQuery, getTodayString())
			err = row.Err()
			if err == nil {
				err = row.Scan(&importer.lessonMaxId)
			}
			if err == nil {
				importer.log.Info("max lesson id taken from the DB", "lesson_id", importer.lessonMaxId)
			}
		}

		if err != nil {
			importer.log.Error("max lesson id read failed", "error", err)
			// set non zero for prevent repeat error
			importer.lessonMaxId = 1
		}
	}

	return importer.lessonMaxId
}

func (importer *CreatedLessonsImporter) setLessonMaxId(newLastId uint) (err error) {
	if importer.lessonMaxId < newLastId {
		importer.lessonMaxId = newLastId

		storageValue := make([]byte, LastLessonIdStorageLength)
		binary.LittleEndian.PutUint64(storageValue, uint64(newLastId))
		err = importer.storage.Set(storageValue)
		if err != nil {
			importer.log.Error("max lesson id write failed", "error", err)
		}
		if importer.lessonMaxIdChan != nil {
			importer.lessonMaxIdChan <- newLastId
		}
	}
	return
}

func (importer *CreatedLessonsImporter) waitForNewLessonMaxId() chan uint {
	importer.lessonMaxIdChan = make(chan uint)
	return importer.lessonMaxIdChan
}
