# Build stage
FROM golang:1.27.5-alpine@sha256:5f45016684b61f62471a0fb44e9f5db16a4583df2cd2897c8e601123415c124d AS builder

WORKDIR /app

# Install build dependencies with retry for unstable networks
RUN apk add --no-cache git || (sleep 5 && apk add --no-cache git)

# Copy go mod files
COPY go.mod go.sum ./

# Download the modules go.sum names and check them against it. The build
# never rewrites go.mod or go.sum: go build fails if they are out of date.
RUN go mod download && go mod verify

# Copy source code
COPY . .

# Build the application with optimizations for target architecture
# The release build passes the version, commit and build time; a local build
# keeps the defaults in internal/buildinfo.
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -trimpath -mod=readonly \
    -ldflags="-w -s \
      -X github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo.Version=${VERSION} \
      -X github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo.Commit=${COMMIT} \
      -X github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo.BuildTime=${BUILD_TIME}" \
    -a -installsuffix cgo \
    -o main ./cmd/agent

# Production stage: Alpine 3.25, pinned by digest (multi-platform index).
# The final image design is left to a later change.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

# busybox, busybox-binsh and ssl_client are raised to the Alpine security
# release (CVE-2026-124747, fixed in 1.38.0-r12) until the base image digest
# is republished with it.
RUN apk --no-cache upgrade busybox busybox-binsh ssl_client \
    && apk --no-cache add ca-certificates

WORKDIR /app/

# Copy the binary from builder
COPY --from=builder /app/main .


# Expose port
EXPOSE 5000

# Set default environment variables
ENV PORT=5000
ENV TRAEFIK_LOG_FILE=

# Set Go runtime environment variables for better memory management
ENV GOGC=50
ENV GOMEMLIMIT=500MiB


# Run the application
CMD ["./main"]