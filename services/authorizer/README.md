[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=authorizer)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/authorizer)

# authorizer

## Shutdown

After a signal the server takes no new connections and gives the requests in progress 20 seconds
to finish: a login in progress writes its event to `authorized-users`. Then the Kafka writer is
closed, once it has written the events it was given, and the process exits 0. It exits 1 when it
cannot start, and at once on a wrong `LISTEN`, which is checked before anything starts.
