package main

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// The limits of the replies to chats that are not logged in. In production, 2026-12-07/08 (36 hours), 9 such
// chats got 17 replies and logins, 3 at most within a minute from one chat (/start twice within a second,
// then the confirmation), and 2 at most within a minute from all of them. The integration test asks for more:
// Test2EnsureAuthFlow gets 6 replies in one chat within seconds (/reset and /start twice, a refused code, and
// an old button after the logout), and tests 3 to 8 log in at the same time, 2 replies each.
const (
	// anonymousChatReplyBurst replies at once to one chat, then one per anonymousChatReplyInterval.
	anonymousChatReplyBurst    = 10
	anonymousChatReplyInterval = 30 * time.Second

	// anonymousReplyRate replies per second to all such chats together, up to anonymousReplyBurst at once
	// (a second of sendRateLimit): a sixth of sendRateLimit, so that many accounts together cannot hold back
	// the score notifications either.
	anonymousReplyRate  = 5
	anonymousReplyBurst = sendRateLimit

	// anonymousChatsCleanupInterval is how often the limiters of the chats that are back to a full burst,
	// which are then the same as new ones, are dropped.
	anonymousChatsCleanupInterval = time.Minute
)

// anonymousLimit names the limit that refused a reply, as the metric and the log say it.
type anonymousLimit string

const (
	anonymousLimitNone  anonymousLimit = ""
	anonymousLimitChat  anonymousLimit = "chat"
	anonymousLimitTotal anonymousLimit = "total"
)

// anonymousReplyLimiter decides whether the bot replies to a chat that is not logged in: with a login link,
// or with the message that a login to confirm is not found. Those replies go through the send rate limiter
// shared with the score notifications, so a flood of messages from such chats would hold back the
// notifications of the students. A refused update is dropped, not queued: the bot does not call the
// authorizer for it either.
type anonymousReplyLimiter struct {
	mutex       sync.Mutex
	total       *rate.Limiter
	chats       map[int64]*rate.Limiter
	lastCleanup time.Time
}

func newAnonymousReplyLimiter() *anonymousReplyLimiter {
	return &anonymousReplyLimiter{
		total: rate.NewLimiter(anonymousReplyRate, anonymousReplyBurst),
		chats: make(map[int64]*rate.Limiter),
	}
}

// Allow takes a reply to the chat at now from both limits, or returns the limit that refuses it. The chat
// is asked first: a chat over its own limit takes nothing from the total, so one chat cannot spend it.
func (limiter *anonymousReplyLimiter) Allow(chatId int64, now time.Time) anonymousLimit {
	limiter.mutex.Lock()
	defer limiter.mutex.Unlock()

	if now.Sub(limiter.lastCleanup) >= anonymousChatsCleanupInterval {
		limiter.cleanup(now)
	}

	chat := limiter.chats[chatId]
	if chat == nil {
		chat = rate.NewLimiter(rate.Every(anonymousChatReplyInterval), anonymousChatReplyBurst)
		limiter.chats[chatId] = chat
	}

	if !chat.AllowN(now, 1) {
		return anonymousLimitChat
	}
	if !limiter.total.AllowN(now, 1) {
		return anonymousLimitTotal
	}
	return anonymousLimitNone
}

// cleanup drops the limiters of the chats that are back to a full burst.
func (limiter *anonymousReplyLimiter) cleanup(now time.Time) {
	for chatId, chat := range limiter.chats {
		if chat.TokensAt(now) >= anonymousChatReplyBurst {
			delete(limiter.chats, chatId)
		}
	}
	limiter.lastCleanup = now
}
