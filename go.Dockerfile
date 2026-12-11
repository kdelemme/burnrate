# syntax=docker/dockerfile:1
# Shared multi-stage build for every Go binary. Build context: repo root.
#   docker build -f go.Dockerfile --build-arg TARGET=apps/api .
# (Named go.Dockerfile, not Dockerfile.go: a .go suffix would be compiled by
# `go build ./...`.)
ARG GO_VERSION=1.27.5

FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG TARGET
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    test -n "${TARGET}" || { echo "TARGET build arg is required (e.g. apps/api)"; exit 1; }; \
    go build -trimpath -ldflags="-s -w" -o /out/app "./${TARGET}"

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/app /app
USER nonroot:nonroot
ENTRYPOINT ["/app"]
