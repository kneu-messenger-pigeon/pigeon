package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/h2non/gock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/stretchr/testify/assert"
	tele "gopkg.in/telebot.v4"
)

func TestAnonymousReplyLimiter(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)

	t.Run("chat", func(t *testing.T) {
		limiter := newAnonymousReplyLimiter()

		for i := 0; i < anonymousChatReplyBurst; i++ {
			assert.Equal(t, anonymousLimitNone, limiter.Allow(1, start), "reply %d", i+1)
		}
		assert.Equal(t, anonymousLimitChat, limiter.Allow(1, start))
		assert.Equal(t, anonymousLimitChat, limiter.Allow(1, start.Add(anonymousChatReplyInterval-time.Second)))

		// another chat has its own limit
		assert.Equal(t, anonymousLimitNone, limiter.Allow(2, start))

		// one more reply per interval
		assert.Equal(t, anonymousLimitNone, limiter.Allow(1, start.Add(anonymousChatReplyInterval)))
		assert.Equal(t, anonymousLimitChat, limiter.Allow(1, start.Add(anonymousChatReplyInterval)))
	})

	t.Run("total", func(t *testing.T) {
		limiter := newAnonymousReplyLimiter()

		for chatId := int64(1); chatId <= anonymousReplyBurst; chatId++ {
			assert.Equal(t, anonymousLimitNone, limiter.Allow(chatId, start), "chat %d", chatId)
		}
		assert.Equal(t, anonymousLimitTotal, limiter.Allow(anonymousReplyBurst+1, start))

		// the total refills at anonymousReplyRate per second
		assert.Equal(t, anonymousLimitNone, limiter.Allow(anonymousReplyBurst+2, start.Add(time.Second/anonymousReplyRate)))
		assert.Equal(t, anonymousLimitTotal, limiter.Allow(anonymousReplyBurst+3, start.Add(time.Second/anonymousReplyRate)))
	})

	t.Run("a chat over its limit takes nothing from the total", func(t *testing.T) {
		limiter := newAnonymousReplyLimiter()

		for i := 0; i < 1000; i++ {
			limiter.Allow(1, start)
		}
		for chatId := int64(2); chatId < 2+anonymousReplyBurst-anonymousChatReplyBurst; chatId++ {
			assert.Equal(t, anonymousLimitNone, limiter.Allow(chatId, start), "chat %d", chatId)
		}
	})

	t.Run("the integration test fits", func(t *testing.T) {
		limiter := newAnonymousReplyLimiter()

		// Test2EnsureAuthFlow: 6 replies to one chat within seconds
		for i := 0; i < 6; i++ {
			assert.Equal(t, anonymousLimitNone, limiter.Allow(104, start.Add(time.Duration(i)*time.Second)), "reply %d", i+1)
		}
		// tests 3 to 8 log in at the same time: /reset and /start each, within a second
		for chatId := int64(105); chatId <= 110; chatId++ {
			for i := 0; i < 2; i++ {
				assert.Equal(t, anonymousLimitNone, limiter.Allow(chatId, start.Add(6*time.Second)), "chat %d", chatId)
			}
		}
	})

	t.Run("cleanup", func(t *testing.T) {
		limiter := newAnonymousReplyLimiter()

		// chat 1 takes one reply, chat 2 all of its burst, within the same cleanup interval
		limiter.Allow(1, start)
		for i := 0; i < anonymousChatReplyBurst; i++ {
			limiter.Allow(2, start.Add(10*time.Second))
		}
		assert.Len(t, limiter.chats, 2)

		// a minute later chat 1 has its burst back, chat 2 has not: only chat 1 is dropped
		cleanupAt := start.Add(anonymousChatsCleanupInterval)
		limiter.Allow(3, cleanupAt)
		assert.Len(t, limiter.chats, 2)
		assert.NotContains(t, limiter.chats, int64(1))
		assert.Contains(t, limiter.chats, int64(2))

		// chat 2 keeps what it spent: one more reply (50 s at one per 30 s), not a new burst
		assert.Equal(t, anonymousLimitNone, limiter.Allow(2, cleanupAt))
		assert.Equal(t, anonymousLimitChat, limiter.Allow(2, cleanupAt))
	})
}

// exhaustAnonymousChatLimit spends the replies to the test chat that its limit allows now.
func exhaustAnonymousChatLimit(telegramController *TelegramController) {
	for telegramController.anonymousReplies.Allow(testTelegramUserId, time.Now()) == anonymousLimitNone {
	}
}

func TestTelegramController_AnonymousFlood(t *testing.T) {
	t.Run("welcome", func(t *testing.T) {
		telegramController := CreateTelegramController(t)
		out := &bytes.Buffer{}
		telegramController.out = out

		userRepository := telegramController.userRepository.(*mocks.UserRepositoryInterface)
		userRepository.On("GetStudent", testTelegramUserIdString).Return(nil).Once()

		exhaustAnonymousChatLimit(telegramController)
		skippedBefore := anonymousRepliesSkippedChatCount.Get()

		// no login link: neither the authorizer nor Telegram is called
		defer gock.Off()
		NewGock().Times(0)

		message := getTestSampleMessage()
		message.Text = startCommand
		telegramController.bot.ProcessUpdate(tele.Update{Message: &message})

		assert.NoError(t, lastTelegramErr)
		assert.True(t, gock.IsDone())
		assert.Equal(t, skippedBefore+1, anonymousRepliesSkippedChatCount.Get())
		assert.Contains(t, out.String(), "anonymous: skipped a reply to a chat that is not logged in, over the chat limit")
	})

	t.Run("code that confirms nothing", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		confirmer := telegramController.authorizationConfirmer.(*mocks.UserAuthorizationConfirmerInterface)
		confirmer.On("Confirm", testTelegramUserIdString, testConfirmationCode).Return(models.LoginNotFound, nil).Once()

		exhaustAnonymousChatLimit(telegramController)
		skippedBefore := anonymousRepliesSkippedChatCount.Get()

		defer gock.Off()
		NewGock().Times(0)

		sendConfirmCode(telegramController)

		assert.NoError(t, lastTelegramErr)
		assert.True(t, gock.IsDone())
		assert.Equal(t, skippedBefore+1, anonymousRepliesSkippedChatCount.Get())
	})

	t.Run("a login is confirmed over the limit too", func(t *testing.T) {
		telegramController := CreateTelegramController(t)

		confirmer := telegramController.authorizationConfirmer.(*mocks.UserAuthorizationConfirmerInterface)
		confirmer.On("Confirm", testTelegramUserIdString, testConfirmationCode).Return(models.LoginConfirmed, nil).Once()

		exhaustAnonymousChatLimit(telegramController)
		skippedBefore := anonymousRepliesSkippedChatCount.Get()

		defer gock.Off()
		NewGock().Times(0)

		sendConfirmCode(telegramController)

		assert.NoError(t, lastTelegramErr)
		assert.Equal(t, skippedBefore, anonymousRepliesSkippedChatCount.Get())
	})

	t.Run("total", func(t *testing.T) {
		assert.Equal(t, anonymousRepliesSkippedTotalCount, anonymousRepliesSkippedCount(anonymousLimitTotal))
		assert.Equal(t, anonymousRepliesSkippedChatCount, anonymousRepliesSkippedCount(anonymousLimitChat))
	})
}
