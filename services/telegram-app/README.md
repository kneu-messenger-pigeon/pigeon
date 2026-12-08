[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=telegram-app)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/telegram-app)

# telegram-app

## Send limit

The bot sends at most 30 messages a second (Telegram's limit for bots), replies and score
notifications together, so a flood of replies holds back the notifications.

Chats that are not logged in get a reply (a login link, or the message that a login to confirm is
not found) within `anonymousReplyLimiter`:
- 10 at once to one chat, then one per 30 seconds;
- 5 a second to all such chats together (30 at once), so that many accounts cannot hold back the
  notifications either.

A refused update is dropped, without a call to the authorizer. A confirmed login is never refused.
`anonymous_replies_skipped_total{limit="chat"|"total"}` counts the refused replies. In production
on 2026-12-07/08, one chat got 3 replies at most within a minute; the integration test gets 6 in
one chat within seconds (`Test2EnsureAuthFlow`).

## Shutdown

After a signal the Kafka consumers, the user count syncer and the delayed deleter of the welcome
messages stop first, then the Telegram bot, through which they send their messages, so that
stopping it does not cut theirs; telebot cancels the Telegram API calls still in progress when it
stops. They get 20 seconds in all; one still running after that is cut off. Then Redis is asked to
save, the Kafka readers leave their consumer group, the writer of the logout events writes those it
was given, and the process exits 0. It exits 1 when it cannot start.
