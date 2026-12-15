[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=authorizer)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/authorizer)

# authorizer

## Login

1. A client (telegram-app) asks `POST /url` for a login link, with the chat as `client_user_id` and
   the bot's deep link `https://t.me/<bot>?start` as `redirect_uri`. Any other `redirect_uri` is
   refused with 400.
2. The student logs in at KNEU. `/complete` writes a `UserAuthorizedEvent` to `authorized-users`
   with the SHA-256 of a new one-time confirmation code, and shows a page, in Ukrainian, that asks
   to confirm the login in Telegram (`templates/confirm.html`): a button to
   `https://t.me/<bot>?start=<code>`, and the QR code of that link for a phone, when the login was
   made on a computer. Until 2026-12-08 `/complete` redirected straight to the link, and a student
   whose browser did not open Telegram was left on t.me with nothing to say that a step was left.
   The page is not cached and sends no referrer. Its reload (a phone reloads a tab that it unloaded
   while the student was in Telegram) shows the same code again for 30 minutes, without KNEU, whose
   code the first request spent; the metric `confirm_page_shown_again_total` counts those.
3. Telegram opens the bot and sends `/start <code>` from the student's chat. The client binds the
   student to the chat only if that chat is the one that asked for the link (`clientframework`
   `UserAuthorizedEventHandler.Confirm`), within 30 minutes (`events.ConfirmationCodeLifetime`),
   and once.

So a login link that someone passes to another student binds nothing: that student's Telegram
sends the code from their own chat. The code itself never goes to Kafka, only its hash.

## Logs

Each record is a line of JSON on stdout (`pkg/logging`); the authorizer is one part, so its records
have no `component`. `LOG_LEVEL` (`debug`, `info`, `warn` or `error`) is the lowest level written, all
of them when it is not set; an unknown value stops the service at start.

- INFO: `server started`, with its `address`, and `server stopped`, with how long the requests in
  progress `took` to finish.
- WARN: `state parse failed`, a login link that is not valid (an expired one is only counted, in
  `auth_error{error="expired_state"}`), and `qr code not drawn`, a confirmation page shown with its
  button only.
- ERROR: a login that failed, `kneu token request failed`, `kneu user request failed` or
  `login event write failed`, and `requests in progress cut` at shutdown.

A request that succeeds writes no record. The error that stops the service is the last record,
`service failed`, on stderr.

## Shutdown

After a signal the server takes no new connections and gives the requests in progress 20 seconds
to finish: a login in progress writes its event to `authorized-users`; those still in progress
after that are cut when the process exits (an ERROR record). Then the Kafka writer is closed, once
it has written the events it was given, and the process exits 0. It exits 1 when it cannot start,
and at once on a wrong `LISTEN`, which is checked before anything starts.
