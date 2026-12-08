package main

import (
	"fmt"
	"github.com/VictoriaMetrics/metrics"
	"sync/atomic"
)

var (
	OnErrorCount         = metrics.NewCounter(`error_count{type="onError"}`)
	OnUpdateErrorCount   = metrics.NewCounter(`error_count{type="onUpdate"}`)
	RateLimitErrorCount  = metrics.NewCounter(`error_count{type="rateLimit"}`)
	TooManyRequestsCount = metrics.NewCounter(`error_count{type="tooManyRequests"}`)

	UnhandledCallbackCount = metrics.NewCounter(`error_count{type="unhandledCallback"}`)
	SlowUpdateCount        = metrics.NewCounter(`error_count{type="slowUpdate"}`)

	// replies to chats that are not logged in that anonymousReplyLimiter refused, by the limit that refused them
	anonymousRepliesSkippedChatCount  = metrics.NewCounter(`anonymous_replies_skipped_total{limit="chat"}`)
	anonymousRepliesSkippedTotalCount = metrics.NewCounter(`anonymous_replies_skipped_total{limit="total"}`)

	DisciplinesListActionRequestTotal  = metrics.NewCounter(`request_total{type="DisciplinesListAction"}`)
	DisciplineScoresActionRequestTotal = metrics.NewCounter(`request_total{type="DisciplineScoresAction"}`)

	// sendWaitingCount is the number of messages waiting for the send rate limiter (shared by replies and notifications)
	sendWaitingCount        atomic.Int64
	RateLimiterWaitingGauge = metrics.NewGauge(`rate_limiter_waiting`, func() float64 {
		return float64(sendWaitingCount.Load())
	})
)

func anonymousRepliesSkippedCount(limit anonymousLimit) *metrics.Counter {
	if limit == anonymousLimitChat {
		return anonymousRepliesSkippedChatCount
	}
	return anonymousRepliesSkippedTotalCount
}

func telegramApiErrorCounter(method string) *metrics.Counter {
	return metrics.GetOrCreateCounter(fmt.Sprintf(`error_count{type="telegramApi",method=%q}`, method))
}
