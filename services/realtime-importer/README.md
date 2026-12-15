[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=realtime-importer)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/realtime-importer)

# realtime-importer

Imports the changes of the primary Dekanat DB as they happen. For each change an event comes from
SQS; the importers poll the DB, write the lessons to `raw-lessons` and the scores to `raw-scores`,
and confirm the events whose changes Kafka has: a confirmed event is deleted from SQS. The max
lesson id of the created lessons and the REGDATE watermark of the updated scores are kept in files
in `STORAGE_DIR`; they move past the rows of a poll only once Kafka has its events.

## Logs

Each record is a line of JSON on stdout (`pkg/logging`), with the part of the importer that writes it
as its `component`, the name the supervisor runs it as: `fetcher`, `deleter`, `created lessons importer`,
`edited lessons importer`, `updated scores importer`, `deleted scores importer`, `current year watcher`.
`LOG_LEVEL` (`debug`, `info`, `warn` or `error`) is the lowest level written, all of them when it is not
set: DEBUG is a record for each event and each check of the DB, INFO the summary of each poll
(`import finished`).

## Shutdown

After a signal the process takes no more events from SQS, and each importer finishes the poll in
progress: its events go to Kafka, then its state file moves past them. The events confirmed by
then are deleted from SQS; SQS delivers the others again after the restart. Then the Kafka reader
and writers are closed and the process exits 0.

The loops get 30 seconds to stop; one still running after that is cut off, and its rows are
imported again after the restart. When a loop stops on its own, the others are stopped too and
the process exits 1, for Docker to restart it.

## Messages that fail to decode

A message whose form is not one of the journal forms is deleted from SQS and logged as a WARN record,
by its SQS id and size, never with its content (the teacher's session id, IP address and form):

```json
{"time":"…","level":"WARN","msg":"message not decoded, deleted","component":"fetcher","message_id":"<id>","bytes":747,"error":"invalid form","form_shape":"n=7, action=-, referer=dekanat.example.com/cgi-bin/teachers.cgi, hasChanges=true, changed=st#_#, fields(4)=n sesID st#_#×2"}
```

The shape (`formShape.go`) tells which form it was: the values of `n` and `action` (`-` when the
form has no such field, `?` when the value is not a number or a word), the page without its query,
whether the capture script saw a change and the fields it saw changed (`unknown` when it did not
say), then the names of the fields, without their values. Each run of digits becomes `#`, so the
score cells of a journal read as `st#_#-#×25`. A message that is not JSON has no shape.
