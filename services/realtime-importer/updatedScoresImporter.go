package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/filestorage"
	"github.com/segmentio/kafka-go"
)

const StorageTimeFormat = time.RFC3339

const UpdateScoreQuery = ScoreSelect + ` WHERE REGDATE > ? AND ID_T_PD_CMS IS NOT NULL ` + ScoreSelectOrderBy

// Holding a cut group.
//
// Dekanat commits every row of T_EV_9 (every half of a lesson) in its own transaction, so the two halves that one save
// writes become visible apart: about 20 ms on average, under half a second at most. A poll that lands between them
// cuts the group, and its second half would come as a second event: a notification, and then an edit of it.
//
// A score edit event says which halves the save changed (dekanatevents.ScoreEditEvent.PreviousScores). When a poll
// reads one half of a lesson for the first time, and an event says that the save changed the other half too,
// the importer holds the group instead of emitting it, and polls on every tick while it holds one. The first poll that
// starts minScoreGroupHoldTime after the hold emits the group: with the other half if it came, and as it is if not.
// That is the next poll, 3 s later, unless two polls come close together: the forced poll on the tick of a regular
// one, or a poll right after one slower than the interval. One poll is enough, as the halves of one save are written
// well under a second apart. A (student, lesson) is held once per scoreChangeExpectationTTL: a half that comes later
// than that poll has missed its group, and waiting would only delay it.
//
// The trust rule: the previous values come from the browser, and anyone can forge them. So they decide only whether
// a group waits, and for one poll at most; never what is stored or notified, which always comes from Firebird.
// A wrong hint costs one poll of delay at most: a change that did not happen holds a group that the next poll emits
// anyway, and a change left out cuts the group, as before the events said what changed.

// minScoreGroupHoldTime is how long a held group waits at least. The halves of one save are written within half
// a second of each other (453 ms at most in the data of the semester), so a poll that starts this long after the hold
// sees the other half if it is coming.
var minScoreGroupHoldTime = time.Second

// scoreChangeExpectationTTL is how long the importer keeps what a score edit event says about the changed halves
// after the poll that took the event from the queue. An event leaves the queue after one poll (confirmed by its first
// rows, or dropped until SQS delivers it again), while a save can take longer than one poll: the longest one observed
// took 6.7 s from its first row to its last.
var scoreChangeExpectationTTL = time.Second * 10

// scoreChangeExpectation is a score edit event that says which halves it changed, with the lesson it names:
// a regular group event names the lesson (LESSON_ID), a custom group event the custom group lesson (CUSTOM_GROUP_LESSON_ID).
type scoreChangeExpectation struct {
	event         dekanatevents.ScoreEditEvent
	lessonId      uint
	isCustomGroup bool
	polledAt      time.Time
}

// scoreGroupKey is the (student, lesson) of a group: the halves of one student's lesson.
type scoreGroupKey struct {
	studentId uint
	lessonId  uint
}

// heldScoreGroup is a group that waits for its other half, with the time of the poll that held it.
type heldScoreGroup struct {
	event  events.ScoreEvent
	heldAt time.Time
}

type UpdatedScoresImporterInterface interface {
	Execute(context context.Context)
	AddEvent(event dekanatevents.ScoreEditEvent)
	GetConfirmed() <-chan dekanatevents.ScoreEditEvent
}

type UpdatedScoresImporter struct {
	out           io.Writer
	db            *sql.DB
	cache         *timeCache
	writer        events.WriterInterface
	storage       filestorage.Interface
	currentYear   CurrentYearGetterInterface
	eventQueue    syncQueue[dekanatevents.ScoreEditEvent]
	confirmed     chan dekanatevents.ScoreEditEvent
	confirmedOnce sync.Once
	lastRegDate   time.Time
	maxLessonId   MaxLessonIdSetterInterface

	// expectations and heldGroups belong to the Execute goroutine: only it reads and writes them, so they need no lock.
	// They live only in memory, so a restart loses the held groups. Their rows are behind the watermark by then,
	// and secondary-db-importer imports them again within its 10-minute cycle.
	expectations []scoreChangeExpectation
	// heldGroups are the groups that wait for their other half, until a later poll completes or releases them.
	heldGroups map[scoreGroupKey]heldScoreGroup
	// recentlyHeld are the groups held within scoreChangeExpectationTTL, by the time they were held.
	recentlyHeld map[scoreGroupKey]time.Time
}

func (importer *UpdatedScoresImporter) Execute(context context.Context) {
	var err error
	nextTick := time.Tick(defaultPollInterval)
	nextRequiredTick := time.Tick(defaultForcePollInterval)

	requiredPoll := true
	for {
		// one snapshot per poll: events added while it runs stay queued for the next poll
		queue := importer.eventQueue.snapshot()
		// a held group waits for one poll only, so poll on every tick while a group is held
		if requiredPoll || len(queue) != 0 || len(importer.heldGroups) != 0 {
			requiredPoll = false
			err = importer.pullUpdatedScores(queue)
			if err != nil {
				fmt.Fprintf(importer.out, "[%s] Failed to fetch updated scores: %s \n", t(), err)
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

func (importer *UpdatedScoresImporter) AddEvent(event dekanatevents.ScoreEditEvent) {
	if !importer.putIntoConfirmedIfSatisfy(&event) {
		importer.eventQueue.add(event)

		if !event.IsCustomGroup() {
			importer.maxLessonId.Set(event.GetLessonId())
		}
	}
}

func (importer *UpdatedScoresImporter) GetConfirmed() <-chan dekanatevents.ScoreEditEvent {
	return importer.confirmedChan()
}

// confirmedChan returns the channel for confirmed events and creates it on first use.
// Execute runs in its own goroutine, while GetConfirmed and AddEvent are called from other ones,
// so the channel is created exactly once under sync.Once: every caller gets the same, non-nil channel.
func (importer *UpdatedScoresImporter) confirmedChan() chan dekanatevents.ScoreEditEvent {
	importer.confirmedOnce.Do(func() {
		importer.confirmed = make(chan dekanatevents.ScoreEditEvent)
	})
	return importer.confirmed
}

// determineConfirmedEvents confirms the satisfied events of the polled snapshot and removes the snapshot
// from the queue. Events added after the snapshot was taken stay queued for the next poll.
func (importer *UpdatedScoresImporter) determineConfirmedEvents(queue []dekanatevents.ScoreEditEvent) {
	for i := range queue {
		if !importer.putIntoConfirmedIfSatisfy(&queue[i]) {
			importer.putIntoConfirmedIfHasNoChanges(&queue[i])
		}
	}

	importer.eventQueue.removeHead(len(queue))
}

func (importer *UpdatedScoresImporter) putIntoConfirmedIfSatisfy(event *dekanatevents.ScoreEditEvent) bool {
	if event.Timestamp <= importer.cache.Get(event.GetLessonId(), event.IsCustomGroup()) {
		importer.confirmedChan() <- *event
		return true
	}
	return false
}

func (importer *UpdatedScoresImporter) putIntoConfirmedIfHasNoChanges(event *dekanatevents.ScoreEditEvent) bool {
	if !event.HasChanges {
		importer.confirmedChan() <- *event
		return true
	}

	return false
}

// pullUpdatedScores imports the scores written since the watermark. queue is the snapshot of the edit events
// that this poll is for: they say which halves to wait for (see "Holding a cut group").
func (importer *UpdatedScoresImporter) pullUpdatedScores(queue []dekanatevents.ScoreEditEvent) error {
	// before the query, so that the query sees all that was written minScoreGroupHoldTime after a hold
	pollStartedAt := time.Now()
	importer.updateScoreChangeExpectations(queue, pollStartedAt)

	fmt.Fprintf(importer.out, "[%s] Check new scores changes after %s \n", t(), importer.getLastRegDate().Format(FirebirdTimeFormat))
	tx, rows, err := queryRowsInTransaction(importer.db, UpdateScoreQuery, importer.getLastRegDate().Format(FirebirdTimeFormat))
	defer closeRowsAndTransaction(rows, tx)
	if err != nil {
		return err
	}
	lessonUpdatedMap := make(map[uint]time.Time)
	customLessonUpdatedMap := make(map[uint]time.Time)

	var messages []kafka.Message
	message := kafka.Message{
		Key: []byte(events.ScoreEventName),
	}
	addMessage := func(event events.ScoreEvent) {
		message.Value, _ = json.Marshal(event)
		messages = append(messages, message)
	}
	// The query orders the rows by ID_OBJ, XI_2, XI_4, so the folder puts the halves of one (student, lesson)
	// that this poll returned into one event, and one message.
	var folder events.ScoreEventFolder
	syncedAt := time.Now()
	pollFrom := importer.getLastRegDate()
	nextLastRegDate := pollFrom
	recordsCount := 0

	// This poll completes or releases the groups held before it, keeps those held too recently,
	// and holds its own ones.
	previouslyHeld := importer.heldGroups
	importer.heldGroups = nil
	// endHold releases a held group that this poll did not complete, unless it was held too recently.
	endHold := func(key scoreGroupKey, held heldScoreGroup) {
		if pollStartedAt.Sub(held.heldAt) < minScoreGroupHoldTime {
			importer.holdGroup(key, held)
		} else {
			heldScoreGroupsReleasedTotal.Inc()
			addMessage(held.event)
		}
	}
	addGroup := func(group events.ScoreEvent, customGroupLessonId sql.NullInt32) {
		key := scoreGroupKey{studentId: group.StudentId, lessonId: group.LessonId}
		if held, isHeld := previouslyHeld[key]; isHeld {
			delete(previouslyHeld, key)
			heldParts := len(held.event.Parts)
			held.event = mergeHeldScoreGroup(group, held.event)
			if len(held.event.Parts) > heldParts {
				heldScoreGroupsCompletedTotal.Inc()
				addMessage(held.event)
			} else {
				// this poll read the held half again, but not the other one
				endHold(key, held)
			}
		} else if importer.isCutGroup(key, &group, customGroupLessonId, pollFrom) {
			if importer.recentlyHeld == nil {
				importer.recentlyHeld = make(map[scoreGroupKey]time.Time)
			}
			importer.recentlyHeld[key] = syncedAt
			importer.holdGroup(key, heldScoreGroup{event: group, heldAt: syncedAt})
		} else {
			addMessage(group)
		}
	}

	customGroupLessonId := sql.NullInt32{}
	// the custom group lesson of the group in the folder: the rows of one lesson share it
	groupCustomGroupLessonId := sql.NullInt32{}

	for rows.Next() {
		header := events.ScoreHeader{SyncedAt: syncedAt, ScoreSource: events.Realtime}
		var part events.ScorePart
		err = rows.Scan(
			&part.Id, &header.StudentId,
			&header.LessonId, &part.LessonPart,
			&customGroupLessonId,
			&header.DisciplineId, &header.Semester,
			&part.Value, &part.IsAbsent,
			&part.UpdatedAt, &part.IsDeleted,
		)
		if err != nil {
			fmt.Fprintf(importer.out, "[%s] Error with fetching score: %s \n", t(), err)
			continue
		}
		recordsCount++
		header.Year = importer.currentYear.GetYear()
		if part.UpdatedAt.After(nextLastRegDate) {
			nextLastRegDate = part.UpdatedAt
		}
		if group, isFinished := folder.Add(header, part); isFinished {
			addGroup(group, groupCustomGroupLessonId)
		}
		groupCustomGroupLessonId = customGroupLessonId
		// The rows are ordered by student, not by REGDATE, so the last row of a lesson need not be its newest one.
		// Keep the newest REGDATE of each lesson: putIntoConfirmedIfSatisfy confirms an edit event by it,
		// and an older one would leave unconfirmed an event whose rows this poll has imported.
		if part.UpdatedAt.After(lessonUpdatedMap[header.LessonId]) {
			lessonUpdatedMap[header.LessonId] = part.UpdatedAt
		}
		importer.maxLessonId.Set(header.LessonId)

		if customGroupLessonId.Valid && part.UpdatedAt.After(customLessonUpdatedMap[uint(customGroupLessonId.Int32)]) {
			customLessonUpdatedMap[uint(customGroupLessonId.Int32)] = part.UpdatedAt
		}
	}
	// the last group has no next row to finish it
	if group, isFinished := folder.Flush(); isFinished {
		addGroup(group, groupCustomGroupLessonId)
	}
	// The bound of a hold: the held groups that this poll did not complete go out as they are,
	// with the SyncedAt of the poll that read them.
	for key, held := range previouslyHeld {
		endHold(key, held)
	}
	err = nil
	fmt.Fprintf(
		importer.out, "[%s] Finished importing updated scores since %s to %s - get %d updated records in %d score events, %d held \n", t(),
		importer.getLastRegDate().Format(FirebirdTimeFormat), nextLastRegDate.Format(FirebirdTimeFormat), recordsCount, len(messages),
		len(importer.heldGroups),
	)

	// The watermark and the lesson timestamps follow every row read, held or not: a poll that holds all its groups
	// must still move past its rows and confirm the edit events they satisfy, as the next poll sends the held groups.
	// Without rows read, setLastRegDate has nothing to change.
	// Kafka gets the scores before the watermark moves past their rows, in memory and in the state file: a failed
	// or cut write leaves the rows to the next poll, or to the next start, instead of losing them.
	if len(messages) != 0 {
		err = importer.writer.WriteMessages(context.Background(), messages...)
	}
	if err == nil {
		err = importer.setLastRegDate(nextLastRegDate)
	}
	if err == nil {
		var lessonId uint
		var updatedAt time.Time
		for lessonId, updatedAt = range lessonUpdatedMap {
			importer.cache.Set(lessonId, false, updatedAt.Unix())
		}

		for lessonId, updatedAt = range customLessonUpdatedMap {
			importer.cache.Set(lessonId, true, updatedAt.Unix())
		}
	}
	return err
}

// updateScoreChangeExpectations forgets the expectations and the holds older than scoreChangeExpectationTTL,
// and adds the expectations of the polled snapshot. Every event is in one snapshot only: determineConfirmedEvents
// removes the snapshot from the queue, and SQS delivers an unconfirmed event again as a new one.
func (importer *UpdatedScoresImporter) updateScoreChangeExpectations(queue []dekanatevents.ScoreEditEvent, now time.Time) {
	expiredAt := now.Add(-scoreChangeExpectationTTL)
	importer.expectations = slices.DeleteFunc(importer.expectations, func(expectation scoreChangeExpectation) bool {
		return !expectation.polledAt.After(expiredAt)
	})
	maps.DeleteFunc(importer.recentlyHeld, func(_ scoreGroupKey, heldAt time.Time) bool {
		return !heldAt.After(expiredAt)
	})

	for i := range queue {
		// an event that does not say what changed, or says that no score did, expects nothing
		if len(queue[i].PreviousScores) != 0 {
			importer.expectations = append(importer.expectations, scoreChangeExpectation{
				event:         queue[i],
				lessonId:      queue[i].GetLessonId(),
				isCustomGroup: queue[i].IsCustomGroup(),
				polledAt:      now,
			})
		}
	}
}

// isCutGroup reports whether the group is worth holding for one more poll: it has one half, which this poll reads
// for the first time, an edit event says that the save changed the other half too, and the (student, lesson)
// was not held within scoreChangeExpectationTTL.
//
// The query reads from the second of the watermark, as REGDATE keeps fractions of a second, so a poll reads again
// the rows of that second. Such a row went out or was held already: holding it again could repeat the hold.
func (importer *UpdatedScoresImporter) isCutGroup(
	key scoreGroupKey, group *events.ScoreEvent, customGroupLessonId sql.NullInt32, pollFrom time.Time,
) bool {
	_, wasHeld := importer.recentlyHeld[key]
	return !wasHeld && len(group.Parts) == 1 && group.Parts[0].UpdatedAt.After(pollFrom) &&
		// a lesson has halves 1 and 2
		importer.isScoreChangeExpected(group.StudentId, group.LessonId, customGroupLessonId, 3-group.Parts[0].LessonPart)
}

// isScoreChangeExpected reports whether an edit event says that the save changed the half of the student's lesson.
// A regular group event names the lesson by its LESSON_ID, a custom group event by its CUSTOM_GROUP_LESSON_ID.
func (importer *UpdatedScoresImporter) isScoreChangeExpected(
	studentId uint, lessonId uint, customGroupLessonId sql.NullInt32, lessonPart uint8,
) bool {
	for i := range importer.expectations {
		expectation := &importer.expectations[i]
		isLesson := expectation.lessonId == lessonId
		if expectation.isCustomGroup {
			isLesson = customGroupLessonId.Valid && expectation.lessonId == uint(customGroupLessonId.Int32)
		}
		if isLesson && expectation.event.IsScoreChanged(int(studentId), lessonPart) {
			return true
		}
	}
	return false
}

func (importer *UpdatedScoresImporter) holdGroup(key scoreGroupKey, held heldScoreGroup) {
	if importer.heldGroups == nil {
		importer.heldGroups = make(map[scoreGroupKey]heldScoreGroup)
	}
	importer.heldGroups[key] = held
}

// mergeHeldScoreGroup adds to the group the held halves that it lacks. The group was read later, so its halves win.
func mergeHeldScoreGroup(group events.ScoreEvent, held events.ScoreEvent) events.ScoreEvent {
	for _, part := range held.Parts {
		if group.GetPart(part.LessonPart) == nil {
			group.Parts = append(group.Parts, part)
		}
	}
	slices.SortFunc(group.Parts, func(a, b events.ScorePart) int {
		return cmp.Compare(a.LessonPart, b.LessonPart)
	})
	return group
}

func (importer *UpdatedScoresImporter) getLastRegDate() time.Time {
	if importer.lastRegDate.IsZero() {
		bytesValue, err := importer.storage.Get()

		if err == nil {
			err = importer.lastRegDate.UnmarshalBinary(bytesValue)
		}

		if err != nil {
			fmt.Fprintf(importer.out, "[%s] Failed to get score Last Rag Date from file %v \n", t(), err)
		}

		if importer.lastRegDate.IsZero() {
			// set non zero for prevent repeat error
			importer.lastRegDate = time.Now().Add(-time.Minute)
		}

		if time.Now().Add(-time.Hour * 6).After(importer.lastRegDate) {
			fmt.Fprintf(importer.out, "[%s] Last Reg Date is too old, set to 6 hours ago \n", t())
			importer.lastRegDate = time.Now().Add(-time.Hour * 6)
		}
	}

	return importer.lastRegDate
}

func (importer *UpdatedScoresImporter) setLastRegDate(newLastRegDate time.Time) (err error) {
	if !importer.lastRegDate.Equal(newLastRegDate) {
		importer.lastRegDate = newLastRegDate.In(time.Local)

		value, _ := importer.lastRegDate.MarshalBinary()
		err = importer.storage.Set(value)

		if err != nil {
			fmt.Fprintf(importer.out, "[%s] Failed to write setLastRegDate %v \n", t(), err)
		}
	}
	return
}
