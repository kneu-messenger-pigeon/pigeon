package framework

import (
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	scoreApi "github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
)

type ScoreChangeEventComposerInterface interface {
	SavePreviousScore(event *events.ScoreChangedEvent)
	BothPreviousScoresSaved(event *events.ScoreChangedEvent) bool
	Compose(event *events.ScoreChangedEvent, currentScore *scoreApi.Score) (previousScore *scoreApi.Score)
}
