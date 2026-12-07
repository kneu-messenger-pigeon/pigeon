[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=score-storage)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/score-storage)

# score-storage

Keeps the scores in Redis and serves them. One process runs two components, which were two
services before, sharing one Redis client:

| Component | Was | Reads | Writes |
| --- | --- | --- | --- |
| `writer` | storage-writer | `raw-scores`, `raw-lessons`, `disciplines`, `meta-events` | Redis; `scores-changes-feed` |
| `api` | score-storage-api | Redis | the score API on `LISTEN`: `GET /v1/students/...`, `GET /healthcheck` |

The writer reads Kafka in the consumer group of the former service, `storage-writer`: keep it, or
all of Kafka is written to Redis again.

Each score change reaches the feed at least once. The script that writes a score to Redis adds the
change, in the same atomic step, to the outbox: the Redis stream `scores_changes_outbox`. An entry
is deleted once its event is in `scores-changes-feed`. On start the writer queues the changes the
outbox still holds, before it reads Kafka: those the process had not written to the feed when it
stopped, even when it was killed, and those still waiting for their lesson. A crash between the write
to Kafka and the delete repeats a notification; it no longer loses one. Each line of the output starts with the name of its
component: `[writer]`, `[api]` or `[supervisor]`.

When a component stops, the other is stopped too and the process exits 1, for Docker to restart
it. After a signal, or after a component stopped, the requests in progress get 10 seconds to
finish and the components 30 seconds to stop; the process exits 0 after a signal. The writer
writes the ready changes to the feed and asks Redis for a background save when it stops; the
changes still waiting for their lesson stay in the outbox.

The address to listen on is checked before anything starts: on a wrong `LISTEN` the process exits
before the writer joins its consumer group.

| Variable | Default | |
| --- | --- | --- |
| `REDIS_DSN` | | required |
| `LISTEN` | `:8080` in the image | required |
| `KAFKA_HOST` | | required |
| `KAFKA_TIMEOUT` | `10` | seconds |
| `KAFKA_ATTEMPTS` | `0`: kafka-go makes 3 | |
| `VICTORIA_METRICS_HOST` | `victoria-metrics:8428` | the metrics are pushed as `instance="score-storage"` |
