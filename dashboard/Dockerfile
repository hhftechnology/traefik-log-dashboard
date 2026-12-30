# The dashboard image: the Go server with the production web assets, and no
# Node runtime, npm, pnpm or node_modules. It builds from locked inputs only:
#   - every base image is pinned by digest,
#   - pnpm is the 12.29.0 release binary, checked against its published
#     checksum; the version must equal packageManager in package.json,
#   - the web install runs against pnpm-lock.yaml with --frozen-lockfile, so
#     a package.json that no longer matches its lock fails the build,
#   - go.sum is verified before the Go server is built.
# The Go sources come from a named build context, so the image builds from
# the repository root with:
#   docker build -f dashboard/Dockerfile --build-context server=server dashboard
# The final stage is also named v4, so --target v4 still selects it.
# Platforms: linux/amd64, linux/arm64 and linux/arm/v7. The build stages run
# on the build platform and cross-compile. Building needs BuildKit (Docker 25
# or later) for ADD --checksum.

ARG BUILDARCH

# pnpm 12.29.0 for musl (Alpine), one stage per build architecture. ADD
# checks the download against the checksum, and the build cache keeps it for
# offline rebuilds. The checksums are the SHA-256 of the npm registry tarballs, whose
# sha512 integrity matches the registry's published value.
FROM scratch AS pnpm-amd64
ADD --checksum=sha256:4b963d7187e4608c82466f26328bce5aefc2986e4941adc439539580cb178ab4 \
    https://registry.npmjs.org/@pnpm/exe.linux-x64-musl/-/exe.linux-x64-musl-12.29.0.tgz /pnpm.tgz

FROM scratch AS pnpm-arm64
ADD --checksum=sha256:a23699500ece22d25ca648aba9965d7f1f501265b0ffe18b27fca58c67eb3dc7 \
    https://registry.npmjs.org/@pnpm/exe.linux-arm64-musl/-/exe.linux-arm64-musl-12.29.0.tgz /pnpm.tgz

# The web app alone (vite build), with the relative base, so the Go server
# can serve one build at any DASHBOARD_BASE_PATH. The files do not depend on
# the target platform, so this stage runs on the build platform with the
# pnpm binary for that platform. That is also why the image builds for
# linux/arm/v7, which has no Node 24 image.
FROM pnpm-${BUILDARCH} AS pnpm-build
FROM --platform=$BUILDPLATFORM node:24.24.0-alpine3.25@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS web-build
COPY --from=pnpm-build /pnpm.tgz /tmp/pnpm.tgz
RUN tar -xzf /tmp/pnpm.tgz -C /tmp package/pnpm \
  && install -m 0755 /tmp/package/pnpm /usr/local/bin/pnpm \
  && rm -rf /tmp/pnpm.tgz /tmp/package \
  && test "$(pnpm --version)" = 12.29.0
WORKDIR /app
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile --ignore-scripts
COPY . .
RUN pnpm run build:client && test -f dist/index.html

# The Go server, cross-compiled on the build platform for the target
# platform. go.sum is checked before anything is built, and the build never
# rewrites go.mod or go.sum.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:5f45016684b61f62471a0fb44e9f5db16a4583df2cd2897c8e601123415c124d AS go-build
WORKDIR /src
COPY --from=server go.mod go.sum ./
RUN go mod download && go mod verify
COPY --from=server . .
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
# The release build passes the version and the full source revision; no
# build time or host detail is embedded, so two builds of one commit match.
ARG VERSION=dev
ARG REVISION=
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} GOARM=${TARGETVARIANT#v} go build \
    -trimpath -mod=readonly \
    -ldflags="-s -w -X github.com/hhftechnology/traefik-log-dashboard/server/internal/buildinfo.version=${VERSION} -X github.com/hhftechnology/traefik-log-dashboard/server/internal/buildinfo.revision=${REVISION}" \
    -o /out/dashboard ./cmd/dashboard \
  && mkdir -p /out/data/v4/dashboard

# distroless static (Debian 13), nonroot tag, pinned by its multi-platform
# index digest: CA certificates, time zone data and a non-root user
# (65532), no shell and no package manager. The health probe is the
# binary's own healthcheck subcommand.
# The final stage runs no command; it is the same for every platform
# (linux/amd64, linux/arm64, linux/arm/v7). No GOMEMLIMIT is set here: the
# Compose file and the chart set it from the container's memory limit.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS v4
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.title="traefik-log-dashboard" \
      org.opencontainers.image.source="https://github.com/hhftechnology/traefik-log-dashboard" \
      org.opencontainers.image.licenses="AGPL-3.0" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"
COPY --from=go-build --chown=65532:65532 /out/dashboard /usr/local/bin/dashboard
COPY --from=web-build /app/dist /app/web
# An empty /data with the v4 state directory (/data/v4/dashboard), owned by
# the non-root user, so a new volume mounted there starts writable. A v3
# volume created by the Node image is owned by root and needs its owner
# changed once.
COPY --from=go-build --chown=65532:65532 /out/data /data
USER 65532:65532
EXPOSE 3000
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/dashboard", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/dashboard"]
