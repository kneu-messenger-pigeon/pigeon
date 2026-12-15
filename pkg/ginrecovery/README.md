[![Release](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml/badge.svg)](https://github.com/kneu-messenger-pigeon/pigeon/actions/workflows/release.yaml)
[![codecov](https://codecov.io/gh/kneu-messenger-pigeon/pigeon/graph/badge.svg?token=3WPXiKvvKA&component=ginrecovery)](https://app.codecov.io/gh/kneu-messenger-pigeon/pigeon/tree/main/pkg/ginrecovery)

`ginrecovery.New(log)` is the recovery middleware of the gin routers of the services (authorizer, the
API of score-storage). A request whose handler panics is answered 500 and is an ERROR record of `log`,
`request panicked`, with its `method`, `path` (without the query), `error` and `stack`; gin prints
nothing on stderr.
