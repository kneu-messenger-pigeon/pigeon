[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=healthcheck-pinger)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/healthcheck-pinger)

### Run
```shell
docker run --rm \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -e COMPOSE_PROJECT_NAME=pigeon-app \
  -e HEALTHCHECK_PING_URL=https://hc-ping.com/cd205764-3489-43d2-9d26-41441830f67d \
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
      - HEALTHCHECK_PING_URL=https://hc-ping.com/cd205764-3489-43d2-9d26-41441830f67d
      - INTERVAL=90
```
