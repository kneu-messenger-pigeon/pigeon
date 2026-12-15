[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)

### Routes
- `/authorizer/complete` and `/authorizer/admin` go to the authorizer: the redirect back from the KNEU login
  and the form of the admin login. Every other path under `/authorizer/` is a 404, `POST /authorizer/url` too:
  telegram-app asks the authorizer for login links inside the Docker network.
- `/healthcheck` (Docker) and `/authorizer/healthcheck` (the uptime monitor) are not logged.
- The access log has the path of each request and its referer, without their query strings.

### Error log
nginx resolves `authorizer` again every 10 seconds (`server authorizer:80 resolve`), so it follows the new
container of a deploy. While the deploy recreates the authorizer, for a few seconds, Docker's DNS has no such
name: nginx then logs `[error] ... authorizer could not be resolved (3: Host not found)` once and answers 502
to a request in that time. One such line at a deploy of the authorizer is expected; more of them, every
10 seconds, mean the authorizer is down.

### Run test
```shell
docker build -t test-nginx . && \
docker run --rm --add-host authorizer:127.0.0.1 --add-host host.docker.internal:host-gateway test-nginx nginx -t
```

### Run container
```shell
docker build -t test-nginx . && \
docker run -it --rm --add-host authorizer:127.0.0.1 --add-host host.docker.internal:host-gateway test-nginx
```


### Docker-compose example
```yaml
services:
  gateway:
    image: ghcr.io/kneu-messenger-pigeon/gateway:main
    restart: always
    ports:
      - "8083:80"
      - "8443:443"

    volumes:
      - type: bind
        source: /etc/letsencrypt/live/example.org
        target: /ssl
        read_only: true
    extra_hosts:
      - "host.docker.internal:host-gateway"
```


### Generate SSL certificate using docker
```
docker run -it --rm -v $(pwd):/export frapsoft/openssl req -x509 -nodes -newkey rsa:4096 -days 1 \
-keyout 'export/privkey.pem' \
-out 'export/fullchain.pem' \
-subj '/CN=localhost'
```
