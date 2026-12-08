package writer

import (
	"github.com/VictoriaMetrics/metrics"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
)

var (
	realtimeScoresChangesCount = metrics.NewCounter(`scores__changes_count{source="realtime"}`)

	secondaryScoresChangesCount = metrics.NewCounter(`scores__changes_count{source="secondary"}`)

	// The stale counters count the halves that ScoreWriter.lua rejected as older than the stored state,
	// by the source of their event: mostly the imports of an older copy of the DB, after realtime-importer
	// wrote a later edit. A stale half that matches the stored state is not counted: it changes nothing.
	realtimeStaleScoresCount = metrics.NewCounter(`scores__stale_count{source="realtime"}`)

	secondaryStaleScoresCount = metrics.NewCounter(`scores__stale_count{source="secondary"}`)

	// unknownStaleScoresCount counts the legacy events, from before ScoreSource
	unknownStaleScoresCount = metrics.NewCounter(`scores__stale_count{source="unknown"}`)
)

// countStaleScores counts the halves that ScoreWriter.lua rejected, by the strings it returned for the halves.
func countStaleScores(source events.ScoreSource, storedValues []string) {
	stale := 0
	for _, storedValue := range storedValues {
		if storedValue == scoreStale {
			stale++
		}
	}

	if stale == 0 {
		return
	} else if source == events.Realtime {
		realtimeStaleScoresCount.Add(stale)
	} else if source == events.Secondary {
		secondaryStaleScoresCount.Add(stale)
	} else {
		unknownStaleScoresCount.Add(stale)
	}
}
