ARG GO_VERSION=${GO_VERSION:-1.27}

# The builder runs on the build host's platform, natively, and cross-compiles for the target
# platform of the image; only the final stage is of the target platform.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS builder
ARG USER=nobody
# directory of the service's main package, relative to the repository root (the build context)
ARG SERVICE_PATH=.

RUN apk update && apk add --no-cache git

WORKDIR /src

RUN cat /etc/passwd | grep "${USER}" > /etc/passwd.user
# proxy.golang.org sometimes resets a download (stream error INTERNAL_ERROR): try 3 times
RUN --mount=type=bind,source=go.sum,target=go.sum \
    --mount=type=bind,source=go.mod,target=go.mod \
    --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod download || { sleep 10; go mod download; } || { sleep 30; go mod download; }

# Build the binary for the target platform. TARGETOS and TARGETARCH are declared only here, so
# that the steps above do not depend on the target platform and run once for all of them.
ARG TARGETOS TARGETARCH
RUN --mount=type=bind,target=. \
    --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -ldflags="-w -s" -tags=nomsgpack -o "/app" "./${SERVICE_PATH}"


# build a small image
FROM alpine
ARG USER=nobody

ENV TZ=Europe/Kyiv
RUN apk add tzdata

COPY --from=builder /etc/passwd.user /etc/passwd
COPY --from=builder "/app" "/app"
WORKDIR /

USER ${USER}
ENTRYPOINT ["/app"]
