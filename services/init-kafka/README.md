[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=init-kafka)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/services/init-kafka)

### Run test Kafka-compatible (Redpanda) cluster

```shell
docker run --rm -p 17092:19092 \
  --name test-kafka \
  redpandadata/redpanda:v26.3.1 \
  redpanda start --mode dev-container --smp 1 \
  --kafka-addr internal://0.0.0.0:9092,external://0.0.0.0:19092 \
  --advertise-kafka-addr internal://localhost:9092,external://localhost:17092
```

### Logs

Each record is a line of JSON on stdout (`pkg/logging`), of all the levels: init-kafka reads no
`LOG_LEVEL`. INFO `started` (its `START_TIMEOUT` and `KAFKA_HOST`), `topics created` (the count) and
`finished` (its `FINISH_TIMEOUT`); a WARN record for each of the 10 attempts to connect that fails; a
DEBUG one for each topic, `topic exists` or `topic to create`; ERROR `topics not created`. The error
that stops it is the last record, `service failed`, on stderr, and it exits 1.

Each request to Kafka has a deadline: a broker that stops answering does not keep init-kafka, and the
services that wait for it, waiting for good. An attempt to connect waits at most 10 seconds for the
answer to its ApiVersions request, the read of the topics 10 seconds too, and the creation of the
missing topics 30 seconds, the default `request.timeout.ms` of the Kafka clients. A read or a creation
that times out stops init-kafka with its error (after ERROR `topics not created` for the creation).
