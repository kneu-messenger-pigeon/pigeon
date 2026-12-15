[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=telegram-app)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/telegram-app)

# telegram-app

## Logs

Each record is a line of JSON on stdout (`pkg/logging`), with the part that writes it as its
`component`: `controller` (the updates and the replies), `telegram api` (the failed and the slow
calls of the Bot API), and from `pkg/clientframework` `executor`, `user authorized consumer`,
`score changed consumer`, `user count syncer`, `delayed deleter`; the records of the Kafka readers
have the `module` `kafkaconsumer` and the `consumer` too.

`LOG_LEVEL` (`debug`, `info`, `warn` or `error`) is the lowest level written, all of them when it is
not set; an unknown value stops the service at start. The records of each level:

- ERROR, work lost: an update that failed (`update failed`, or `telegram error` outside an update);
  a score change, a login or a logout message not sent (`score change send failed`, with the lesson,
  the student and the chat; `user authorized action failed`); a failed call to Redis (`previous
  score write failed`, `score message id save failed`, `user count sync failed`, `delete task not
  queued`, `delete task not read`, `delete task not dequeued`: the delayed deleter tries again a
  minute later); a welcome message not deleted (`message delete failed`); at the stop, parts still
  running after 20 seconds (`components still running, exit anyway`), a failed save of Redis
  (`redis save failed`) and a failed close of the clients (`clients close failed`). The Kafka
  readers write `fetch failed`, `message skipped` and `commit failed`. A chat that blocked the bot
  (or is gone) is no error: a score change for it logs it out, and its login or logout message and
  the delete of its welcome message are dropped.
- WARN, unexpected but handled: a reply not sent or not cleaned up (`auth url request failed`,
  `welcome message send failed`, `logout message send failed`, `discipline scores send failed`,
  `reply markup not removed`); an update still in progress after 5 seconds; a callback without a
  handler; an input dropped (`login without a confirmation code dropped`, `score change without
  lesson parts, skipped`, `wrong lesson part, skipped`, `delete task not decoded, dropped`); a
  failed ping of Redis at the start (`redis ping failed`); an event the Kafka readers retry; a line
  that go-redis writes itself, as a failed dial (msg and `module` `go-redis`, the line as `text`).
  At most once in 30 seconds for each kind, with the count of those left out as `suppressed`: a
  failed or slow Telegram API call (component `telegram api`), a send held by the rate limiter or
  by Telegram's flood limit, and a skipped reply to a chat that is not logged in.
- INFO: the start and the stop of the controller and the consumers, the user count, and an event
  the Kafka readers handled after retries.
- DEBUG: a record for each update handled (`update handled`, with the time of its stages as
  `trace`), an edit of a score message that changed nothing, each commit of the Kafka readers, and
  a welcome message deleted by two instances that overlap (`delete task dequeued by another
  deleter`: the delayed deleter of each dequeues only the task that it handled).
  The records of each update received, each step of a score change and each score message sent,
  edited or deleted are written only when `DEBUG=true` too; production does not set it.

The error that stops the service is the last record (`service failed`), on stderr.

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
