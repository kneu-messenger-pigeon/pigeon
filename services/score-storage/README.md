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
to Kafka and the delete repeats a notification; it no longer loses one.

Each record is a line of JSON on stdout (`pkg/logging`); those of the writer have
`"component":"writer"`, those of the supervisor `"module":"supervisor"`; go-redis writes its own
lines (a failed dial) as WARN records of `"module":"go-redis"`, with the line as `text`. A failed
write of the feed is
an ERROR record (the changes stay queued and the next tick writes them), each write of it a DEBUG one.
Those of the API have `"component":"api"`: a request writes none, unless its handler panics, which is
answered 500 and is an ERROR record `request panicked` (`method`, `path`, `error`, `stack`;
`pkg/ginrecovery`); what its HTTP server reports on its error log is a record `http server error`, with
the line as `error`: WARN for an accept that it failed and retries, ERROR for the rest, as a panic
outside gin.

## Stale score events

`raw-scores` keeps no order per student: realtime-importer and secondary-db-importer both write it,
to 2 partitions, under one key, and the writer reads them in parallel. So the import of a copy of
the DB can come after a later edit that realtime-importer wrote: a score set at 09:50, the copy
taken at 10:00, the score corrected at 10:02, then the import of the copy would put the 09:50
score back, and notify the student of it.

The script that writes the scores therefore keeps, per half of a lesson, the update time of the
state it stored: `T_EV_9.REGDATE`, the `UpdatedAt` of the event's half, in unix seconds. They are
in the hash `<year>:<semester>:score_versions:<student>:<discipline>`, next to the scores hash
`<year>:<semester>:scores:<student>:<discipline>` and with the same fields, `<lesson>:<half>`.
Only the writer reads it; the API and every other reader are unchanged. It starts with the year,
so the change of the year deletes it with the scores. A half that differs from the stored state
is applied unless it was updated strictly before it:

- a stale half is rejected: no change in Redis, no change event, no outbox entry. The writer
  counts it in `scores__stale_count{source="realtime"|"secondary"|"unknown"}`; a stale half that
  matches the stored state changes nothing and is not counted;
- a tie applies: deleting a lesson may leave `REGDATE` as it was, so its deletion has the time
  of the score it deletes;
- a deleted half keeps its time, as a tombstone, so a score from before the deletion does not come
  back. A deleted half that has no score and no time gets none, so the deletions of halves that
  never had a score take no memory;
- an event with no time (a zero `UpdatedAt`) is applied and leaves the stored time as it is;
- a half with no stored time takes any event: the scores written before the times were kept.
  The first event of a half with a time stores it, a matching one too, so the first reindex
  writes the times of all stored scores.

The times take about as much memory as the scores hashes they sit next to: on Redis 8.12,
about 20 bytes per half plus 75 per (student, discipline), 1.03 to 1.2 times the scores hash
of the same halves.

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
| `LOG_LEVEL` | all the levels | `debug`, `info`, `warn` or `error`: the lowest level written |
| `VICTORIA_METRICS_HOST` | `victoria-metrics:8428` | the metrics are pushed as `instance="score-storage"` |
