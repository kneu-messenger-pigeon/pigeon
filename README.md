# KNEU Messenger Pigeon

Services, libraries and tests of KNEU Messenger Pigeon in one Go module,
`github.com/kneu-messenger-pigeon/pigeon`.

> **Migration in progress.** This repository replaces 25 repositories of the
> organization; their history is imported, their tags are not. Until the
> cutover, the old repositories still release the production images: the
> images built here are tagged `mono-test`, which nothing deploys.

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

## CI/CD

- **[Test](.github/workflows/test.yaml)**, on pull requests: `go vet` and the tests
  of the whole module. [build/coverage-gate.sh](build/coverage-gate.sh) checks the
  coverage of each unit's own package: 100%, or 0 under `testing/`.
- **[Release](.github/workflows/release.yaml)**, on push to `main`: the tests, then
  the images of [build/images](build/images) whose build inputs the push changed,
  pushed to `ghcr.io/kneu-messenger-pigeon/<name>`. One `image-built` dispatch then
  has [pigeon-app](https://github.com/kneu-messenger-pigeon/pigeon-app) test and
  deploy them. Run it by hand to rebuild all the images or some of them.
- **[Browser tests](.github/workflows/run-browser-integration-tests.yaml)** of
  realtime-capture: weekly during the semesters, after each deploy of
  realtime-capture and after their image changes.

The repository variable `RELEASE_TO_PRODUCTION` switches production on: until it
is `true`, images are tagged `mono-test`, pigeon-app is not dispatched, and the
scheduled and dispatched browser tests are skipped.

```sh
build/images.sh changed origin/main   # the images the local changes affect
build/images.sh dockerfile telegram-app > /tmp/Dockerfile
docker build -f /tmp/Dockerfile --build-arg SERVICE_PATH=services/telegram-app .
```
