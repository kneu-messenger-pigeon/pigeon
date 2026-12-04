[![Release](https://github.com/kneu-messenger-pigeon/init-kafka/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/init-kafka/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/init-kafka/branch/main/graph/badge.svg?token=6MFQNOFBIT)](https://codecov.io/gh/kneu-messenger-pigeon/init-kafka)

### Run test Kafka-compatible (Redpanda) cluster

```shell
docker run --rm -p 17092:19092 \
  --name test-kafka \
  redpandadata/redpanda:v26.3.1 \
  redpanda start --mode dev-container --smp 1 \
  --kafka-addr internal://0.0.0.0:9092,external://0.0.0.0:19092 \
  --advertise-kafka-addr internal://localhost:9092,external://localhost:17092
```
