package clientframework

import (
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
)

type ScoreChangeEventComposerInterface interface {
	SavePreviousScore(event *events.ScoreChangedEvent)
	BothPreviousScoresSaved(event *events.ScoreChangedEvent) bool
	Compose(event *events.ScoreChangedEvent, currentScore *scoreapi.Score) (previousScore *scoreapi.Score)
}
