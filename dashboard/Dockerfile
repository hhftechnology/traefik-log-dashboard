# The dashboard image builds from locked inputs only:
#   - every base image is pinned by digest,
#   - pnpm is the 12.29.0 release binary, checked against its published
#     checksum; the version must equal packageManager in package.json and in
#     runtime/package.json,
#   - every install runs against a pnpm-lock.yaml with --frozen-lockfile, so
#     a package.json that no longer matches its lock fails the build.
# The compiler packages (python3, make, g++) come from the Alpine 3.25
# repository unpinned; they stay in the build stages.
# The Node 24 images are published for linux/amd64 and linux/arm64 (and
# s390x); pnpm stages exist for amd64 and arm64. Building needs BuildKit
# (Docker 25 or later) for ADD --checksum.

ARG TARGETARCH
ARG BUILDARCH

# pnpm 12.29.0 for musl (Alpine), one stage per architecture. ADD checks the
# download against the checksum, and the build cache keeps it for offline
# rebuilds. The checksums are the SHA-256 of the npm registry tarballs, whose
# sha512 integrity matches the registry's published value.
FROM scratch AS pnpm-amd64
ADD --checksum=sha256:4b963d7187e4608c82466f26328bce5aefc2986e4941adc439539580cb178ab4 \
    https://registry.npmjs.org/@pnpm/exe.linux-x64-musl/-/exe.linux-x64-musl-12.29.0.tgz /pnpm.tgz

FROM scratch AS pnpm-arm64
ADD --checksum=sha256:a23699500ece22d25ca648aba9965d7f1f501265b0ffe18b27fca58c67eb3dc7 \
    https://registry.npmjs.org/@pnpm/exe.linux-arm64-musl/-/exe.linux-arm64-musl-12.29.0.tgz /pnpm.tgz

FROM pnpm-${TARGETARCH} AS pnpm

# Node 24.24.0 on Alpine 3.25 with pnpm on the PATH, for the build stages.
FROM node:24.24.0-alpine3.25@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS node-pnpm
COPY --from=pnpm /pnpm.tgz /tmp/pnpm.tgz
RUN tar -xzf /tmp/pnpm.tgz -C /tmp package/pnpm \
  && install -m 0755 /tmp/package/pnpm /usr/local/bin/pnpm \
  && rm -rf /tmp/pnpm.tgz /tmp/package \
  && test "$(pnpm --version)" = 12.29.0

# Stage 1: build the client (Vite) and the server (TypeScript).
FROM node-pnpm AS build

WORKDIR /app

# Package files first, so the install layer is reused until they change.
# The build needs no install scripts: esbuild finds its platform package
# without one, and the compiled SQLite module is only needed at runtime.
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile --ignore-scripts

COPY . .

# Accept build-time base path (defaults to /)
ARG VITE_BASE_PATH=/
ENV VITE_BASE_PATH=${VITE_BASE_PATH}

RUN pnpm run build

# Stage 2: the server's runtime dependencies only, from their own lock in
# runtime/, so the image does not carry the client's packages.
FROM node-pnpm AS runtime-deps

# better-sqlite3 11.10.0 publishes no prebuilt binary for Node 24 on musl,
# so it compiles here. The compiler stays in this stage. node-gyp is the
# copy inside the pinned Node image and the headers are the image's own
# (npm_config_nodedir), and build_from_source skips the prebuilt-binary
# download, so the compile downloads nothing.
RUN apk add --no-cache python3 make g++ \
  && ln -s /usr/local/lib/node_modules/npm/node_modules/node-gyp/bin/node-gyp.js /usr/local/bin/node-gyp
ENV npm_config_nodedir=/usr/local \
    npm_config_build_from_source=true

WORKDIR /app
COPY runtime/package.json runtime/pnpm-lock.yaml runtime/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile --prod \
  && node -e "new (require('better-sqlite3'))(':memory:').exec('select 1')"

# Target v4: the Go dashboard server with the production web assets and no
# Node runtime, npm, pnpm or node_modules. The Go sources come from a named
# build context, so this target builds from the repository root with:
#   docker build -f dashboard/Dockerfile --build-context server=server \
#     --target v4 dashboard
# The default target (the last stage) stays the Node image until the Node
# server is retired; building it needs no server context.

# The web app alone (vite build), with the relative base, so the Go server
# can serve one build at any DASHBOARD_BASE_PATH. The files do not depend on
# the target platform, so this stage runs on the build platform with the
# pnpm binary for that platform. That is also why the v4 image builds for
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
ARG VERSION=dev
ARG REVISION=unknown
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} GOARM=${TARGETVARIANT#v} go build \
    -trimpath -mod=readonly \
    -ldflags="-s -w -X main.version=${VERSION} -X main.revision=${REVISION}" \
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

# Stage 3: the Node runtime. pnpm is not part of it.
FROM node:24.24.0-alpine3.25@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f

# busybox, busybox-binsh and ssl_client are raised to the Alpine security
# release (CVE-2026-124747, fixed in 1.38.0-r12) until the base image digest
# is republished with it.
RUN apk --no-cache upgrade busybox busybox-binsh ssl_client

WORKDIR /app
ENV NODE_ENV=production

COPY --from=runtime-deps /app/package.json ./package.json
COPY --from=runtime-deps /app/node_modules ./node_modules

# Copy built client assets
COPY --from=build /app/dist ./dist

# Copy built server
COPY --from=build /app/dist-server ./dist-server

# Copy entrypoint
COPY docker-entrypoint.sh /docker-entrypoint.sh
RUN chmod +x /docker-entrypoint.sh

# Create data directory for SQLite
RUN mkdir -p /data

EXPOSE 3000

ENV PORT=3000
ENV DATA_DIR=/data

ENTRYPOINT ["/docker-entrypoint.sh"]
CMD ["node", "dist-server/index.js"]
