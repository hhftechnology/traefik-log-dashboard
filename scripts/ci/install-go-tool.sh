#!/usr/bin/env bash
# Builds a Go command-line tool at a pinned version with some of its
# dependencies raised to patched versions, for tools whose own release
# depends on modules with known vulnerabilities.
#
#   scripts/ci/install-go-tool.sh BIN_DIR PACKAGE@VERSION [MODULE@VERSION...]
#
# The tool is built inside a throwaway module that requires it, so every
# module comes through the Go checksum database. Each MODULE@VERSION is then
# required at that version (it may only raise one), the build uses the local
# toolchain only (GOTOOLCHAIN=local), which must be at least the Go floor,
# and the binary is checked with govulncheck -mode=binary (govulncheck must
# be on the PATH), which fails on any finding. Exits 1 when a check fails.
set -euo pipefail

GO_FLOOR=1.27.5

if [ $# -lt 2 ]; then
  echo "usage: install-go-tool.sh BIN_DIR PACKAGE@VERSION [MODULE@VERSION...]" >&2
  exit 2
fi
bin_dir=$1
tool=$2
shift 2
package=${tool%@*}
mkdir -p "$bin_dir"
bin_dir=$(cd "$bin_dir" && pwd)

export GOTOOLCHAIN=local GOFLAGS=-mod=mod CGO_ENABLED=0

have=$(go env GOVERSION)
have=${have#go}
if [ "$(printf '%s\n%s\n' "$GO_FLOOR" "$have" | sort -V | head -1)" != "$GO_FLOOR" ]; then
  echo "install-go-tool: Go $have is below the floor $GO_FLOOR" >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
go mod init tools.local/build >/dev/null 2>&1
go get "$tool"
for module in "$@"; do
  before=$(go list -m -f '{{.Version}}' "${module%@*}" 2>/dev/null || true)
  if [ -n "$before" ] && [ "$(printf '%s\n%s\n' "$before" "${module#*@}" | sort -V | tail -1)" != "${module#*@}" ]; then
    echo "install-go-tool: $module would lower ${module%@*} from $before" >&2
    exit 1
  fi
  go get "$module"
done
want=${tool#*@}
got=$(go list -m -f '{{.Version}}' "$(go list -f '{{.Module.Path}}' "$package")")
if [ "$got" != "$want" ]; then
  echo "install-go-tool: $package resolved to $got, expected $want" >&2
  exit 1
fi
name=$(basename "$package")
if [[ $name =~ ^v[0-9]+$ ]]; then name=$(basename "$(dirname "$package")"); fi
go build -trimpath -ldflags '-s -w' -o "$bin_dir/$name" "$package"
govulncheck -mode=binary "$bin_dir/$name"
echo "install-go-tool: built $bin_dir/$name from $tool with Go $have"
