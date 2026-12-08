#!/usr/bin/env sh
set -e
NAME=test-nginx
docker rm -f $NAME 2>/dev/null || true

sed -i.bak 's/--interval=[^ ]*/--interval=2s/g' Dockerfile

trap 'echo "exit - $?"; rm Dockerfile; mv Dockerfile.bak Dockerfile; docker rm -f $NAME' EXIT HUP INT QUIT PIPE TERM

docker build -t $NAME .
docker run -d --rm --add-host authorizer:127.0.0.1 --add-host host.docker.internal:host-gateway --name $NAME $NAME

echo "Container run success"
docker ps -a

sleep 2

docker logs $NAME 2>&1
docker logs $NAME 2>&1 | grep "Use default ssl certificates from /ssl-default"

docker exec $NAME nginx -t

docker ps -f name=$NAME -f health=healthy
sleep 3
HEALTHY=$(docker ps -f name=$NAME -f health=healthy --quiet | wc -l)
if [ "$HEALTHY" -eq 1 ]; then
  echo "Container $NAME is healthy"
else
  echo "Container $NAME is not healthy"
  exit 1
fi

# The healthchecks are not in the access log, other requests are
docker exec $NAME wget -q -O /dev/null http://127.0.0.1/authorizer/healthcheck || true
# An access log line has the status after the request; an error log line ends the request with a quote and a comma
if docker logs $NAME 2>&1 | grep -E '"GET /(authorizer/)?healthcheck HTTP/[0-9.]+" [0-9]'; then
  echo "The healthchecks are in the access log"
  exit 1
fi
docker exec $NAME wget -q -O /dev/null http://127.0.0.1/not-found || true
docker logs $NAME 2>&1 | grep -q 'GET /not-found'
docker exec $NAME wget -q -O /dev/null http://127.0.0.1/authorizer/not-found || true
docker logs $NAME 2>&1 | grep -qE '"GET /authorizer/not-found HTTP/[0-9.]+" [0-9]'
echo "The access log has other requests and no healthchecks"

# Only the routes a browser needs go to the authorizer. Here it does not run, so a proxied request fails with
# 502 (and an error log line on stderr); the others get the 404 of nginx.
docker exec $NAME wget -q -O /dev/null --post-data '' http://127.0.0.1/authorizer/url || true
docker logs $NAME 2>/dev/null | grep -qE '"POST /authorizer/url HTTP/[0-9.]+" 404 '
docker exec $NAME wget -q -O /dev/null 'http://127.0.0.1/authorizer/complete?code=SECRET-CODE&state=SECRET-STATE' \
  --header 'Referer: https://auth.kneu.test/oauth?state=SECRET-REFERER' || true
docker logs $NAME 2>/dev/null | grep -qE '"GET /authorizer/complete HTTP/[0-9.]+" 502 [0-9]+ "https://auth.kneu.test/oauth" '
echo "The authorizer gets the login completion, not POST /url"

# The access log (stdout) has neither the query string of a request nor that of its referer
if docker logs $NAME 2>/dev/null | grep SECRET; then
  echo "The access log has a query string"
  exit 1
fi
echo "The access log has no query strings"
