# KNEU Messenger Pigeon

Services, libraries and tests of KNEU Messenger Pigeon in one Go module,
`github.com/kneu-messenger-pigeon/pigeon`.

This repository replaces 25 repositories of the organization: their history is
imported, their tags are not. Since 2026-12-06 it releases the production images.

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
| `testing/integration-testing` | Integration tests run by pigeon-deploy | integration-testing |
| `testing/dekanat-db-mock` | Firebird image with the Dekanat schema | dekanat-db-mock |
| `testing/realtime-capture-browser-integration-tests` | Browser tests of realtime-capture | same name |
| `deploy/dev` | Local environment: Kafka, Redis, init-kafka | dev-enviroment |
| `build/Dockerfile` | Dockerfile of the Go services | github-workflows |

Deployment stays in [pigeon-deploy](https://github.com/kneu-messenger-pigeon/pigeon-deploy),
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
  has [pigeon-deploy](https://github.com/kneu-messenger-pigeon/pigeon-deploy) test and
  deploy them. Run it by hand to rebuild all the images or some of them.
- **[Browser tests](.github/workflows/run-browser-integration-tests.yaml)** of
  realtime-capture. They depend on the Dekanat, a system outside this project, so they
  run only when what they test changes: after each deploy of realtime-capture, and
  after a push changes the event schema in `pkg/dekanatevents` or the tests. They and
  the integration test of pigeon-deploy share the SQS queue of realtime events, so they
  never run at the same time: Release dispatches pigeon-deploy only after them.
- **[openvpn-connect](.github/actions/openvpn-connect/action.yml)**: the action that
  connects a job to an OpenVPN server, with the keys from secrets. The browser tests use it,
  and so do the integration test and the deploy of pigeon-deploy, as
  `kneu-messenger-pigeon/pigeon/.github/actions/openvpn-connect@main`.

The repository variable `RELEASE_TO_PRODUCTION` is `true`. Removing it takes this
repository out of production, to roll back to the old repositories: images are
then tagged `mono-test`, pigeon-deploy is not dispatched, and the dispatched
browser tests are skipped.

```sh
build/images.sh changed origin/main   # the images the local changes affect
build/images.sh dockerfile telegram-app > /tmp/Dockerfile
docker build -f /tmp/Dockerfile --build-arg SERVICE_PATH=services/telegram-app .
```
