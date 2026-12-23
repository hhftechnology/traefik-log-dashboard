# The agent image: a static Go binary on distroless, run as a non-root user.
#
# Every base image is pinned by its multi-platform index digest. The binary
# is cross-compiled on the build platform, so linux/amd64, linux/arm64 and
# linux/arm/v7 all build without emulation, and the final stage runs no
# command at all.

# Build stage: Go 1.27.5 on the build platform.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:5f45016684b61f62471a0fb44e9f5db16a4583df2cd2897c8e601123415c124d AS builder

WORKDIR /src

# Download the modules go.sum names and check them against it. The build
# never rewrites go.mod or go.sum: go build fails if they are out of date.
COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY . .

# The release build passes the version, commit and build time; a local
# build keeps the defaults in internal/buildinfo. TARGETVARIANT is v7 for
# linux/arm/v7, so GOARM becomes 7; it is empty, and unused, elsewhere.
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} GOARM=${TARGETVARIANT#v} go build \
    -trimpath -mod=readonly \
    -ldflags="-s -w \
      -X github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo.Version=${VERSION} \
      -X github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo.Commit=${COMMIT} \
      -X github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo.BuildTime=${BUILD_TIME}" \
    -o /out/agent ./cmd/agent \
  && mkdir -p /out/data/v4/agent

# distroless static (Debian 13), nonroot tag, pinned by its multi-platform
# index digest: CA certificates, time zone data and a non-root user (65532),
# no shell and no package manager. The health probe is the binary's own
# healthcheck subcommand, so the image needs no wget or curl.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

ARG VERSION=dev
ARG COMMIT=unknown
LABEL org.opencontainers.image.title="traefik-log-dashboard-agent" \
      org.opencontainers.image.source="https://github.com/hhftechnology/traefik-log-dashboard" \
      org.opencontainers.image.licenses="AGPL-3.0" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"

COPY --from=builder --chown=65532:65532 /out/agent /usr/local/bin/agent
# An empty /data with the v4 state directory (/data/v4/agent), owned by the
# non-root user, so a new volume mounted there starts writable. A v3 volume
# created by the root image is owned by root and needs its owner changed
# once. The log files are read only and can be mounted read-only.
COPY --from=builder --chown=65532:65532 /out/data /data

WORKDIR /app
USER 65532:65532
EXPOSE 5000

ENV PORT=5000 \
    TRAEFIK_LOG_FILE= \
    GOGC=50 \
    GOMEMLIMIT=500MiB

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/agent", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/agent"]
