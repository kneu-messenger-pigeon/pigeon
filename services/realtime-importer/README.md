[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=realtime-importer)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/realtime-importer)

# realtime-importer

Imports the changes of the primary Dekanat DB as they happen. For each change an event comes from
SQS; the importers poll the DB, write the lessons to `raw-lessons` and the scores to `raw-scores`,
and confirm the events whose changes Kafka has: a confirmed event is deleted from SQS. The max
lesson id of the created lessons and the REGDATE watermark of the updated scores are kept in files
in `STORAGE_DIR`; they move past the rows of a poll only once Kafka has its events.

## Shutdown

After a signal the process takes no more events from SQS, and each importer finishes the poll in
progress: its events go to Kafka, then its state file moves past them. The events confirmed by
then are deleted from SQS; SQS delivers the others again after the restart. Then the Kafka reader
and writers are closed and the process exits 0.

The loops get 30 seconds to stop; one still running after that is cut off, and its rows are
imported again after the restart. When a loop stops on its own, the others are stopped too and
the process exits 1, for Docker to restart it.
