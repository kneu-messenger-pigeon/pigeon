# KNEU Messenger Pigeon

Services, libraries and tests of KNEU Messenger Pigeon in one Go module,
`github.com/kneu-messenger-pigeon/pigeon`.

> **Migration in progress.** This repository replaces 25 repositories of the
> organization; their history is imported, their tags are not. Until the
> cutover, images are still built and released by the old repositories, and
> this repository has no CI of its own yet.

## Layout

| Directory | What it holds | Old repository |
| --- | --- | --- |
| `pkg/events` | Kafka events and topic names shared by all services | events |
| `pkg/dekanatevents` | Events captured from the Dekanat web UI | dekanat-events |
| `pkg/scoreapi` | Types of the score-storage-api API | score-api |
| `pkg/scoreclient` | Client of score-storage-api | score-client |
| `pkg/authorizerclient` | Client of authorizer | authorizer-client |
| `pkg/clientframework` | Framework of messenger clients (telegram-app) | client-framework |
| `pkg/filestorage` | A value kept in a file, cached in memory | fileStorage |
| `pkg/victoriametricsinit` | VictoriaMetrics setup | victoria-metrics-init |
| `services/<name>` | One Docker image each, `ghcr.io/kneu-messenger-pigeon/<name>` | same name |
| `testing/integration-testing` | Integration tests run by pigeon-app | integration-testing |
| `testing/dekanat-db-mock` | Firebird image with the Dekanat schema | dekanat-db-mock |
| `testing/realtime-capture-browser-integration-tests` | Browser tests of realtime-capture | same name |
| `deploy/dev` | Local environment: Kafka, Redis, init-kafka | dev-enviroment |
| `build/Dockerfile` | Dockerfile of the Go services | github-workflows |

Deployment stays in [pigeon-app](https://github.com/kneu-messenger-pigeon/pigeon-app),
and [realtime-capture](https://github.com/kneu-messenger-pigeon/realtime-capture)
stays a repository of its own.

## Build and test

```sh
go build ./...
go vet -tags test ./...
go test -tags test ./...
```

The `test` build tag excludes each service's `main.go` from the tests.
