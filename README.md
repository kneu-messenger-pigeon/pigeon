# KNEU Messenger Pigeon
[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon)

Services, libraries and tests of KNEU Messenger Pigeon in one Go module,
`github.com/kneu-messenger-pigeon/pigeon`: a microservice architecture in a monorepo. Each
service is a Docker image of its own and talks to the others through Kafka and HTTP; the
packages of `pkg/` are the code they share.

## Layout

| Directory | What it holds |
| --- | --- |
| `pkg/events` | Kafka events and topic names shared by all services |
| `pkg/kafkaconsumer` | The consume loop and reader config of the Kafka consumers |
| `pkg/dekanatevents` | Events captured from the Dekanat web UI |
| `pkg/scoreapi` | Types of the score-storage API |
| `pkg/scoreclient` | Client of score-storage |
| `pkg/authorizerapi` | Types of the authorizer API |
| `pkg/authorizerclient` | Client of authorizer |
| `pkg/clientframework` | Framework of messenger clients (telegram-app) |
| `pkg/filestorage` | A value kept in a file, cached in memory |
| `pkg/supervisor` | Runs the components of a service in one process |
| `pkg/logging` | The loggers of the services: log/slog records as JSON lines, and the levels they use |
| `pkg/ginrecovery` | Recovery of the gin routers: a panic is answered 500 and logged |
| `pkg/victoriametricsinit` | VictoriaMetrics setup |
| `services/<name>` | One Docker image each, `ghcr.io/kneu-messenger-pigeon/<name>` |
| `testing/integration-testing` | Integration tests run by pigeon-deploy |
| `testing/dekanat-db-mock` | Firebird image with the Dekanat schema |
| `testing/realtime-capture-browser-integration-tests` | Browser tests of realtime-capture |
| `deploy/dev` | Local environment: Redpanda as in production (`localhost:29092`), Redpanda Console (`localhost:8092`), init-kafka, Redis, Dekanat (Firebird) |
| `build/Dockerfile` | Dockerfile of the Go services |

Deployment lives in [pigeon-deploy](https://github.com/kneu-messenger-pigeon/pigeon-deploy);
[realtime-capture](https://github.com/kneu-messenger-pigeon/realtime-capture) is a
repository of its own.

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
  coverage of each unit: 100%, or 0 under `testing/`. A unit is a directory under `pkg/`,
  `services/` or `testing/`; the packages nested in a package of `pkg/` or in a service count
  towards it, except mocks and the code protoc generates. The tests a
  change does not affect are not run again: `go test` takes their results and coverage from
  the build cache of the last run on main, while their packages, the packages those depend on,
  and the environment variables and files the tests read are the same.
  [build/set-mtimes.sh](build/set-mtimes.sh) gives the files of the checkout the same
  modification times in each run, by which `go test` compares them. A test that has Docker
  read files of the repository opens or stats them itself, so that `go test` sees them too.
- **[Release](.github/workflows/release.yaml)**, on push to `main`: the tests, then
  the images of [build/images](build/images) whose build inputs changed since the last
  Release of a push that succeeded (a push whose Release GitHub cancelled, or that failed, is
  built with the next one),
  pushed to `ghcr.io/kneu-messenger-pigeon/<name>`. One `image-built` dispatch then
  has [pigeon-deploy](https://github.com/kneu-messenger-pigeon/pigeon-deploy) test and
  deploy them, once all of them are built: when the build of one fails, nothing is deployed
  until a re-run of the failed job builds it. Run it by hand to rebuild all the images or some of them. The build of a Go
  service starts from the Go build cache its last build left, kept with actions/cache: Docker's
  own cache keeps the layers, not the cache mounts of build/Dockerfile.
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

```sh
build/images.sh changed origin/main   # the images the local changes affect
build/images.sh dockerfile telegram-app > /tmp/Dockerfile
docker build -f /tmp/Dockerfile --build-arg SERVICE_PATH=services/telegram-app .
```

A Go service's image runs as the user its line in [build/images](build/images) gives,
nobody by default; build one that runs as root with `--build-arg USER=root`.
