[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=victoriametricsinit)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/pkg/victoriametricsinit)

`InitMetrics(instance)` pushes the metrics of the process to `VICTORIA_METRICS_HOST`
(`victoria-metrics:8428`) every `VICTORIA_METRICS_INTERVAL` (10s), as `instance="<instance>"`. When it
cannot start the push, the service goes on without metrics, and it writes an ERROR record on stderr,
`{"level":"ERROR","msg":"metrics push not started","module":"victoriametricsinit","error":"…"}`, of a
logger of its own: it is not given the one of the service.
