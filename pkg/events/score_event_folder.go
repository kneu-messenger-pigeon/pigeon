package events

// ScoreEventFolder folds the rows of one T_EV_9 read into ScoreEvents, one per (student, lesson).
//
// The read must be ordered by ID_OBJ, XI_2, XI_4, the order of UNIQUE INDEX UNQ1_T_EV_9,
// so that the halves of one (student, lesson) come in adjacent rows. The folder then keeps only the event
// it is building: no buffering, no extra query, O(1) memory over the rows.
// The index is unique and XI_4 is only 1 or 2, so a group has at most two rows,
// and seeing both halves means the group is complete.
type ScoreEventFolder struct {
	event   ScoreEvent
	started bool
}

// Add folds one row into the event being built. When the row belongs to another (student, lesson),
// Add returns the finished event and starts the next one from the row.
func (folder *ScoreEventFolder) Add(header ScoreHeader, part ScorePart) (finished ScoreEvent, isFinished bool) {
	if folder.started &&
		folder.event.StudentId == header.StudentId && folder.event.LessonId == header.LessonId &&
		folder.event.GetPart(part.LessonPart) == nil {
		folder.event.Parts = append(folder.event.Parts, part)
		if last := len(folder.event.Parts) - 1; folder.event.Parts[last-1].LessonPart > part.LessonPart {
			folder.event.Parts[last-1], folder.event.Parts[last] = folder.event.Parts[last], folder.event.Parts[last-1]
		}
		return
	}

	finished, isFinished = folder.Flush()
	folder.event = ScoreEvent{
		ScoreHeader: header,
		Parts:       append(make([]ScorePart, 0, 2), part),
	}
	folder.started = true
	return
}

// Flush returns the event being built, if there is one, and empties the folder.
// Call it after the last row: the last group has no next row to finish it.
func (folder *ScoreEventFolder) Flush() (finished ScoreEvent, isFinished bool) {
	finished, isFinished = folder.event, folder.started
	folder.event = ScoreEvent{}
	folder.started = false
	return
}
