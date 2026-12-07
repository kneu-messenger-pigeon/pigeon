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
all of Kafka is written to Redis again. Each line of the output starts with the name of its
component: `[writer]`, `[api]` or `[supervisor]`.

When a component stops, the other is stopped too and the process exits 1, for Docker to restart
it. After a signal, or after a component stopped, the requests in progress get 10 seconds to
finish and the components 30 seconds to stop; the process exits 0 after a signal. The writer
asks Redis for a background save when it stops.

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
