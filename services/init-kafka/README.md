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
