[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=healthcheck-pinger)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/healthcheck-pinger)

### Run
```shell
docker run --rm \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -e COMPOSE_PROJECT_NAME=pigeon-app \
  -e HEALTHCHECK_PING_URL=https://hc-ping.com/<your-check-uuid> \
  -e INTERVAL=10 \
  ghcr.io/kneu-messenger-pigeon/healthcheck-pinger:main
```

### Docker compose example
```yaml
services:
  healthcheck-pinger:
    image: ghcr.io/kneu-messenger-pigeon/healthcheck-pinger:main
    restart: always
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
    environment:
      - COMPOSE_PROJECT_NAME
      - HEALTHCHECK_PING_URL=https://hc-ping.com/<your-check-uuid>
      - INTERVAL=90
```

### Stop
SIGINT, SIGTERM or SIGQUIT stops the pinger once the check in progress has sent its ping. A signal
that comes while the pinger lists the containers cancels the list, and the pinger stops at once with
no ping: a restart or a redeploy of the pinger does not report the project down.

### Logs
Each record is a line of JSON on stdout (`pkg/logging`). `LOG_LEVEL` (`debug`, `info`, `warn` or
`error`) is the lowest level written, all of them when it is not set; an unknown value stops the
pinger at start, as a wrong `DOCKER_HOST` does.

- INFO `started`: the configuration, with the ping URL as its scheme and host only: its path is the
  key of the check.
- `containers list failed`, when the Docker API does not answer, with `failures`, the failed checks
  in a row: WARN while `ERROR_THRESHOLD` holds back the fail ping and the next tick tries again, ERROR
  once the fail ping is sent.
- ERROR `ping failed`, when the ping does not reach the check.
