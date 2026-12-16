#!/usr/bin/env bash
# Builds helm from its release tag with the patched Go toolchain and installs
# it, because the official release binaries are built with an older Go and
# golang.org/x/net that have known vulnerabilities.
#
#   scripts/ci/install-helm.sh BIN_DIR
#
# The build:
#   - clones the tag and checks that it points at the expected commit,
#   - raises golang.org/x/net to the patched version,
#   - builds with the local toolchain only (GOTOOLCHAIN=local), which must be
#     at least the Go floor,
#   - checks the binary with govulncheck -mode=binary (govulncheck must be on
#     the PATH) and fails on any finding.
# Exits 1 when a check fails.
set -euo pipefail

HELM_VERSION=v4.3.3
HELM_COMMIT=cd79a8946f4c14b5c153fe988f14d0b2fe32f11c
XNET_VERSION=v0.64.0
GO_FLOOR=1.27.5

bin_dir=${1:?usage: install-helm.sh BIN_DIR}
mkdir -p "$bin_dir"
bin_dir=$(cd "$bin_dir" && pwd)

export GOTOOLCHAIN=local GOFLAGS=-mod=mod CGO_ENABLED=0

have=$(go env GOVERSION)
have=${have#go}
if [ "$(printf '%s\n%s\n' "$GO_FLOOR" "$have" | sort -V | head -1)" != "$GO_FLOOR" ]; then
  echo "install-helm: Go $have is below the floor $GO_FLOOR" >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

git -c advice.detachedHead=false clone --quiet --depth 1 --branch "$HELM_VERSION" \
  https://github.com/helm/helm "$work/helm"
cd "$work/helm"
commit=$(git rev-parse HEAD)
if [ "$commit" != "$HELM_COMMIT" ]; then
  echo "install-helm: tag $HELM_VERSION points at $commit, expected $HELM_COMMIT" >&2
  exit 1
fi

go get "golang.org/x/net@$XNET_VERSION"
go mod tidy
go build -trimpath \
  -ldflags "-s -w -X helm.sh/helm/v4/internal/version.version=$HELM_VERSION -X helm.sh/helm/v4/internal/version.gitCommit=$HELM_COMMIT" \
  -o "$bin_dir/helm" ./cmd/helm

govulncheck -mode=binary "$bin_dir/helm"
built="$("$bin_dir/helm" version --template '{{.Version}}')"
if [ "$built" != "$HELM_VERSION" ]; then
  echo "install-helm: the binary reports version '$built', expected $HELM_VERSION" >&2
  exit 1
fi
"$bin_dir/helm" version
