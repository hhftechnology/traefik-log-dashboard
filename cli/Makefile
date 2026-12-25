# Traefik Log Dashboard CLI Makefile

# Variables
BINARY_NAME=traefik-log-dashboard
GO=go
GOFLAGS=-v
BUILD_DIR=bin
VERSION?=dev
COMMIT?=$(shell git rev-parse --short=7 HEAD 2>/dev/null || echo "unknown")
# Builds are reproducible: the build time comes from SOURCE_DATE_EPOCH, or
# from the time of the last commit when that is not set.
SOURCE_DATE_EPOCH?=$(shell git log -1 --format=%ct 2>/dev/null || echo 0)
BUILD_TIME?=$(shell date -u -d "@$(SOURCE_DATE_EPOCH)" +"%Y-%m-%dT%H:%M:%SZ" 2>/dev/null || date -u -r "$(SOURCE_DATE_EPOCH)" +"%Y-%m-%dT%H:%M:%SZ")
BUILDINFO=github.com/hhftechnology/traefik-log-dashboard/cli/internal/buildinfo
LDFLAGS=-ldflags "-s -w -X $(BUILDINFO).Version=$(VERSION) -X $(BUILDINFO).Commit=$(COMMIT) -X $(BUILDINFO).BuildTime=$(BUILD_TIME)"
SHA256=$(shell command -v sha256sum >/dev/null 2>&1 && echo sha256sum || echo "shasum -a 256")

# Release targets as os/arch[/arm], the same list as the release workflow.
# Binaries are named as the release names them:
# traefik-log-dashboard-cli-<version>-<os>-<arch>[v<arm>][.exe]
TARGETS=linux/amd64 linux/arm64 linux/arm/7 linux/386 \
	darwin/amd64 darwin/arm64 \
	freebsd/amd64 freebsd/arm64 \
	windows/amd64 windows/arm64 windows/386

# Default target
.PHONY: all
all: clean build

# Build the application
.PHONY: build
build:
	@echo "Building $(BINARY_NAME)..."
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 $(GO) build $(GOFLAGS) -trimpath $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/traefik-log-dashboard

# Build every release target into BUILD_DIR, with a SHA256SUMS file.
# Check the result with: bash scripts/check-targets.sh
.PHONY: build-all
build-all: clean
	@echo "Building $(words $(TARGETS)) release targets..."
	@mkdir -p $(BUILD_DIR)
	@set -e; for target in $(TARGETS); do \
		goos=$${target%%/*}; rest=$${target#*/}; goarch=$${rest%%/*}; goarm=""; \
		case "$$rest" in */*) goarm=$${rest#*/};; esac; \
		suffix=""; if [ "$$goos" = windows ]; then suffix=.exe; fi; \
		name="$(BINARY_NAME)-cli-$(VERSION)-$$goos-$$goarch$${goarm:+v$$goarm}$$suffix"; \
		echo "  $$name"; \
		CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch GOARM=$$goarm \
			$(GO) build -trimpath $(LDFLAGS) -o "$(BUILD_DIR)/$$name" ./cmd/traefik-log-dashboard; \
	done
	@cd $(BUILD_DIR) && $(SHA256) $(BINARY_NAME)-cli-* > SHA256SUMS
	@echo "Built $(words $(TARGETS)) binaries and SHA256SUMS in $(BUILD_DIR)/"

# Install the application
.PHONY: install
install: build
	@echo "Installing $(BINARY_NAME)..."
	$(GO) install $(LDFLAGS) ./cmd/traefik-log-dashboard

# Run the application with demo data
.PHONY: run
run: build
	@echo "Running $(BINARY_NAME) with demo data..."
	./$(BUILD_DIR)/$(BINARY_NAME) --demo

# Run the application with custom log file
.PHONY: run-file
run-file: build
	@echo "Running $(BINARY_NAME) with log file..."
	@if [ -z "$(FILE)" ]; then \
		echo "Usage: make run-file FILE=/path/to/access.log"; \
		exit 1; \
	fi
	./$(BUILD_DIR)/$(BINARY_NAME) --file $(FILE)

# Run the application connecting to agent
.PHONY: run-agent
run-agent: build
	@echo "Running $(BINARY_NAME) with agent..."
	./$(BUILD_DIR)/$(BINARY_NAME) --url http://localhost:5000

# Run tests
.PHONY: test
test:
	@echo "Running tests..."
	$(GO) test $(GOFLAGS) ./...

# Run tests with coverage
.PHONY: test-coverage
test-coverage:
	@echo "Running tests with coverage..."
	$(GO) test -cover -coverprofile=coverage.out ./...
	$(GO) tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report generated: coverage.html"

# Run tests with race detector
.PHONY: test-race
test-race:
	@echo "Running tests with race detector..."
	$(GO) test -race $(GOFLAGS) ./...

# Run benchmarks
.PHONY: bench
bench:
	@echo "Running benchmarks..."
	$(GO) test -bench=. -benchmem ./...

# Clean build artifacts
.PHONY: clean
clean:
	@echo "Cleaning build artifacts..."
	@rm -rf $(BUILD_DIR)
	@rm -f coverage.out coverage.html
	@$(GO) clean

# Format code
.PHONY: fmt
fmt:
	@echo "Formatting code..."
	$(GO) fmt ./...

# Lint code
.PHONY: lint
lint:
	@echo "Linting code..."
	@if command -v golangci-lint > /dev/null; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint not installed. Install with: go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest"; \
	fi

# Vet code
.PHONY: vet
vet:
	@echo "Vetting code..."
	$(GO) vet ./...

# Run all checks (fmt, vet, lint, test)
.PHONY: check
check: fmt vet lint test

# Download dependencies
.PHONY: deps
deps:
	@echo "Downloading dependencies..."
	$(GO) mod download
	$(GO) mod verify

# Tidy dependencies
.PHONY: tidy
tidy:
	@echo "Tidying dependencies..."
	$(GO) mod tidy

# Update dependencies
.PHONY: update
update:
	@echo "Updating dependencies..."
	$(GO) get -u ./...
	$(GO) mod tidy

# Generate documentation
.PHONY: docs
docs:
	@echo "Generating documentation..."
	@if command -v godoc > /dev/null; then \
		echo "Starting godoc server at http://localhost:6060"; \
		godoc -http=:6060; \
	else \
		echo "godoc not installed. Install with: go install golang.org/x/tools/cmd/godoc@latest"; \
	fi

# Show help
.PHONY: help
help:
	@echo "Traefik Log Dashboard CLI - Available targets:"
	@echo ""
	@echo "  make build          - Build the application"
	@echo "  make build-all      - Build the 11 release targets with SHA256SUMS"
	@echo "  make install        - Install the application"
	@echo "  make run            - Run with demo data"
	@echo "  make run-file       - Run with log file (use FILE=/path/to/log)"
	@echo "  make run-agent      - Run connecting to agent"
	@echo "  make test           - Run tests"
	@echo "  make test-coverage  - Run tests with coverage report"
	@echo "  make test-race      - Run tests with race detector"
	@echo "  make bench          - Run benchmarks"
	@echo "  make clean          - Clean build artifacts"
	@echo "  make fmt            - Format code"
	@echo "  make lint           - Lint code (requires golangci-lint)"
	@echo "  make vet            - Vet code"
	@echo "  make check          - Run all checks (fmt, vet, lint, test)"
	@echo "  make deps           - Download dependencies"
	@echo "  make tidy           - Tidy dependencies"
	@echo "  make update         - Update dependencies"
	@echo "  make docs           - Generate and serve documentation"
	@echo "  make help           - Show this help message"
	@echo ""
	@echo "Examples:"
	@echo "  make build"
	@echo "  make run"
	@echo "  make run-file FILE=/var/log/traefik/access.log"
	@echo "  make test-coverage"

# Development mode - watch for changes and rebuild
.PHONY: dev
dev:
	@echo "Development mode - watching for changes..."
	@if command -v air > /dev/null; then \
		air; \
	else \
		echo "air not installed. Install with: go install github.com/cosmtrek/air@latest"; \
		echo "Falling back to simple rebuild..."; \
		while true; do \
			make build && ./$(BUILD_DIR)/$(BINARY_NAME) --demo; \
			sleep 2; \
		done; \
	fi