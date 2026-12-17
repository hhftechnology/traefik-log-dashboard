#!/usr/bin/env bash
# Checks that the code generated from the API contract is up to date.
#
# Regenerates the Go server bindings (server/internal/httpapi/gen, with the
# oapi-codegen version pinned by the tool directive in server/go.mod) and the
# TypeScript types (dashboard/src/api/schema.d.ts, with the openapi-typescript
# version pinned in dashboard/package.json), then fails when the result
# differs from what is committed, including new files that are not committed.
# A failure leaves the regenerated files in place: review them and commit.
#
# Needs Go 1.27.5 or later, and the dashboard's dependencies installed
# (pnpm install --frozen-lockfile in dashboard/).
#
# Exit status: 0 up to date, 1 drift or a failed generator, 2 a missing tool.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"
gen_paths=(server/internal/httpapi/gen dashboard/src/api/schema.d.ts)

command -v go >/dev/null || { echo "check-contract: go not found: install Go 1.27.5 or later" >&2; exit 2; }
ts_gen="$root/dashboard/node_modules/.bin/openapi-typescript"
if [ ! -x "$ts_gen" ]; then
	echo "check-contract: openapi-typescript not installed: run pnpm install --frozen-lockfile in dashboard/" >&2
	exit 2
fi

echo "Generating the Go server bindings"
(cd server && go generate ./internal/httpapi/...)

echo "Generating the TypeScript types"
(cd dashboard && "$ts_gen" ../api/openapi.yaml --output src/api/schema.d.ts --check) || {
	echo "check-contract: dashboard/src/api/schema.d.ts is out of date" >&2
	(cd dashboard && "$ts_gen" ../api/openapi.yaml --output src/api/schema.d.ts) >/dev/null
}

status=0
if ! git diff --exit-code --stat -- "${gen_paths[@]}"; then
	status=1
fi
untracked="$(git status --porcelain --untracked-files=all -- "${gen_paths[@]}" | grep '^??' || true)"
if [ -n "$untracked" ]; then
	printf 'Generated files that are not committed:\n%s\n' "$untracked"
	status=1
fi
if [ "$status" -ne 0 ]; then
	echo "check-contract: the generated code differs from api/openapi.yaml." >&2
	echo "Regenerate (cd server && go generate ./internal/httpapi/...; cd dashboard && pnpm run generate:api) and commit the result." >&2
	exit 1
fi
echo "The generated Go and TypeScript code matches api/openapi.yaml."
