[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=telegram-app)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/telegram-app)

# telegram-app

## Shutdown

After a signal the Kafka consumers, the user count syncer and the delayed deleter of the welcome
messages stop first, then the Telegram bot, through which they send their messages, so that
stopping it does not cut theirs; telebot cancels the Telegram API calls still in progress when it
stops. They get 20 seconds in all; one still running after that is cut off. Then Redis is asked to
save, the Kafka readers leave their consumer group, the writer of the logout events writes those it
was given, and the process exits 0. It exits 1 when it cannot start.
