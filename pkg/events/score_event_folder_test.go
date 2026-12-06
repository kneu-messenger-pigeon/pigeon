package events

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestScoreEventFolder(t *testing.T) {
	syncedAt := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	header := func(studentId uint, lessonId uint) ScoreHeader {
		return ScoreHeader{
			StudentId: studentId, LessonId: lessonId, DisciplineId: 7,
			Year: 2026, Semester: 1, SyncedAt: syncedAt, ScoreSource: Secondary,
		}
	}
	part := func(id uint, lessonPart uint8, value float32) ScorePart {
		return ScorePart{Id: id, LessonPart: lessonPart, ScoreValue: ScoreValue{Value: value}}
	}

	type row struct {
		header ScoreHeader
		part   ScorePart
	}
	fold := func(rows []row) (folded []ScoreEvent) {
		folder := ScoreEventFolder{}
		for _, r := range rows {
			if event, ok := folder.Add(r.header, r.part); ok {
				folded = append(folded, event)
			}
		}
		if event, ok := folder.Flush(); ok {
			folded = append(folded, event)
		}
		return
	}

	t.Run("no rows", func(t *testing.T) {
		assert.Empty(t, fold(nil))
	})

	t.Run("adjacent halves of one student's lesson fold into one event", func(t *testing.T) {
		folded := fold([]row{
			{header(1, 10), part(100, 1, 5)},
			{header(1, 10), part(101, 2, 4)},
			{header(1, 11), part(102, 2, 3)},
			{header(2, 10), part(103, 1, 2)},
		})

		assert.Equal(t, []ScoreEvent{
			{ScoreHeader: header(1, 10), Parts: []ScorePart{part(100, 1, 5), part(101, 2, 4)}},
			{ScoreHeader: header(1, 11), Parts: []ScorePart{part(102, 2, 3)}},
			{ScoreHeader: header(2, 10), Parts: []ScorePart{part(103, 1, 2)}},
		}, folded)
	})

	t.Run("halves out of order are sorted by lesson part", func(t *testing.T) {
		folded := fold([]row{
			{header(1, 10), part(101, 2, 4)},
			{header(1, 10), part(100, 1, 5)},
		})

		assert.Equal(t, []ScoreEvent{
			{ScoreHeader: header(1, 10), Parts: []ScorePart{part(100, 1, 5), part(101, 2, 4)}},
		}, folded)
	})

	t.Run("a repeated half starts a new event", func(t *testing.T) {
		folded := fold([]row{
			{header(1, 10), part(100, 1, 5)},
			{header(1, 10), part(104, 1, 3)},
		})

		assert.Equal(t, []ScoreEvent{
			{ScoreHeader: header(1, 10), Parts: []ScorePart{part(100, 1, 5)}},
			{ScoreHeader: header(1, 10), Parts: []ScorePart{part(104, 1, 3)}},
		}, folded)
	})

	t.Run("finished events do not share parts", func(t *testing.T) {
		folder := ScoreEventFolder{}
		folder.Add(header(1, 10), part(100, 1, 5))
		first, ok := folder.Add(header(2, 10), part(101, 1, 4))
		assert.True(t, ok)
		folder.Add(header(2, 10), part(102, 2, 3))
		second, _ := folder.Flush()

		assert.Equal(t, []ScorePart{part(100, 1, 5)}, first.Parts)
		assert.Equal(t, []ScorePart{part(101, 1, 4), part(102, 2, 3)}, second.Parts)
	})

	t.Run("flush empties the folder", func(t *testing.T) {
		folder := ScoreEventFolder{}
		folder.Add(header(1, 10), part(100, 1, 5))
		_, ok := folder.Flush()
		assert.True(t, ok)

		_, ok = folder.Flush()
		assert.False(t, ok)
	})
}
