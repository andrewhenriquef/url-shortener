# syntax=docker/dockerfile:1
# check=error=true

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.25@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS build
ARG TARGETOS TARGETARCH
WORKDIR /src

# 1. Dependencies first: this layer is reused until go.mod or go.sum change.
COPY go.mod go.sum* ./
# Modules are written into this layer on purpose: a cache mount is not part of the layer
# cache, so an offline compile step could find it empty.
RUN go mod download

# 2. Source last: this layer changes on every edit.
COPY . .
# No network here: everything was downloaded above, so the compile step cannot fetch anything.
RUN --network=none \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

# Tests run in the builder, offline. Not part of the shipped image: `docker build --target test .`
FROM build AS test
RUN --network=none \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go test -v ./...

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS final
ARG REVISION
LABEL org.opencontainers.image.source="https://github.com/andrewhenriquef/url-shortener" \
      org.opencontainers.image.revision="${REVISION}"
COPY --link --from=build /out/api /api
USER 65532:65532
EXPOSE 8080 9090
ENTRYPOINT ["/api"]
