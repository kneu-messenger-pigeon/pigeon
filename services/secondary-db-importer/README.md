[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=secondary-db-importer)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/secondary-db-importer)

# secondary-db-importer

Imports the secondary Dekanat DB, a copy of the Dekanat DB restored from time to time, to Kafka.
One process runs four components, which were four services before:

| Component | Was | Reads | Writes |
| --- | --- | --- | --- |
| `watcher` | secondary-db-watcher | the DB, every `PAUSE_AFTER_SUCCESS` seconds | `meta-events`: `CurrentYearEvent` when the education year changes, `SecondaryDbLoadedEvent` when a new copy is loaded |
| `disciplines` | secondary-db-disciplines-importer | `SecondaryDbLoadedEvent`, `CurrentYearEvent` | `disciplines` |
| `lessons` | secondary-db-lessons-importer | `SecondaryDbLoadedEvent` | `raw-lessons`; `meta-events`: `LessonTypesList`, then `SecondaryDbLessonProcessedEvent` |
| `scores` | secondary-db-scores-importer | `SecondaryDbLessonProcessedEvent` | `raw-scores`; `meta-events`: `SecondaryDbScoreProcessedEvent` |

The importers read `meta-events` in the consumer groups of the former services,
`secondary-db-{disciplines,lessons,scores}-importer`: keep them, or the events are imported again.
An importer that fails to import an event imports it again, 1 second later, then twice as long
after each failure up to 30 seconds, until it succeeds or the process stops: it logs each attempt,
and counts it in `kafka_consumer_retries_total`. An event that does not decode is logged and
skipped.
Each record is a line of JSON on stdout (`pkg/logging`), with the component that writes it as its
`component`: `watcher`, `disciplines`, `lessons` or `scores`; the records of the supervisor have
`"module":"supervisor"` instead. The watcher writes a WARN record for each failed check and an ERROR
one when `ERROR_COUNT_TO_BREAK` of them in a row stop it; an importer an INFO record for each event
it receives and each import it finishes, a WARN one for an import that fails (the consumer then
logs what it does with the event). DEBUG is each check of the watcher, each interval of scores, and
an import that a shutdown cuts.
The first interval of scores that fails stops the import, with a WARN record `interval failed`:
the queries and writes of the other intervals are cancelled, and each interval cut so is a DEBUG
record `interval cancelled`, not a failure.

When a component stops, the others are stopped too and the process exits, for Docker to restart it.
After a signal, or after a component stopped, the others get 30 seconds to stop. Exit codes:
0 after a signal, 3 when the watcher failed `ERROR_COUNT_TO_BREAK` times in a row, 1 otherwise.

So a watcher that fails `ERROR_COUNT_TO_BREAK` checks in a row restarts the importers too, where
before only its own container restarted. An import stops on the signal, and when another component
stops: its queries and writes are cancelled, and its event, not committed, is imported again after
the restart. An import of disciplines or lessons cut so is a DEBUG record `import cancelled`, with
how far it went; for scores, each interval it was importing is a DEBUG record `interval cancelled`.
An import done before the signal still sends what it has to (`LessonTypesList`,
`SecondaryDbLessonProcessedEvent`, `SecondaryDbScoreProcessedEvent`), and an event whose imports are
all done is committed.
While the watcher keeps failing with the DB reachable, for example on a storage file it cannot
read, an import longer than about `ERROR_COUNT_TO_BREAK` × `PAUSE_AFTER_ERROR` seconds never
completes: fix the cause of the watcher's errors.

## Configuration

Environment variables, or a `.env` file in the working directory (see [.env.example](.env.example)):

| Variable | Default | Used by |
| --- | --- | --- |
| `SECONDARY_DEKANAT_DB_DSN` | required | all |
| `DEKANAT_DB_DRIVER_NAME` | `firebirdsql` | all |
| `KAFKA_HOST` | required | all |
| `KAFKA_TIMEOUT` | `10` seconds | the importers' readers |
| `KAFKA_ATTEMPTS` | `0`, which kafka-go takes as 3 | the importers' readers |
| `STORAGE_FILE` | `storage.json`; `/storage/storage.json` in the image | watcher |
| `PAUSE_AFTER_SUCCESS` | `600` seconds | watcher |
| `PAUSE_AFTER_ERROR` | `60` seconds | watcher |
| `ERROR_COUNT_TO_BREAK` | `3` | watcher |
| `WORKER_POOL_SIZE` | `4` | scores |
| `LOG_LEVEL` | all the levels; `debug`, `info`, `warn` or `error` is the lowest level written | all |
| `VICTORIA_METRICS_HOST`, `VICTORIA_METRICS_INTERVAL` | `victoria-metrics:8428`, `10s` | metrics push |

A connection to the DB idle for 5 minutes is closed. With `PAUSE_AFTER_SUCCESS` longer than that,
each check of the watcher opens a new connection, to the copy restored since the last check, and the
restore does not have to shut down the DB (`gfix -shut`) to cut off a connection to the old copy.

`STORAGE_FILE` keeps the last state of the DB the watcher saw. The image declares `/storage` a
volume: mount the same volume there on each deploy. With an empty one the watcher takes the DB as
new and sends it with a zero previous time: the lessons and scores importers then import all the DB
holds, which is the current education year, and the disciplines importer the years from August
two years before. The scores importer walks that range back in 8-hour chunks, down to year 1, so
most of its queries find nothing.

The image runs as nobody. A new volume takes `/storage` from the image, writable by any user; a
volume whose files root created, as the volume of `secondary-db-watcher` did, cannot be written by
nobody: give the service a new volume, or `chown -R 65534:65534` the old one.
