#!/usr/bin/env bash
# Lints the v1 API contract and checks the conventions every operation shares
# (api/README.md explains them).
#
# Two passes:
#   1. Redocly CLI, pinned below and run with pnpm dlx (never installed
#      globally), validates the document as OpenAPI 3.1 with the rules in
#      api/redocly.yaml.
#   2. A convention check reads the bundled document and fails when:
#      - openapi is not 3.1.x, info.version is empty or the first server URL
#        does not end in /api/v1;
#      - a shared component listed in `shared` below is missing;
#      - an operation has no operationId, no security list of its own, no
#        x-permission or x-timeout-class, or a malformed value in one of them;
#      - a public operation (x-permission: public) names a security scheme, or
#        a protected one has an empty security list;
#      - an operation has no 2xx or 3xx answer (redocly's 2xx rule is off for
#        the redirect-only operations), does not answer 500, or a protected one does not answer
#        401 and 403;
#      - an error response (4XX or 5XX) is not a $ref into
#        #/components/responses;
#      - a response does not send the X-Request-Id header, or an operation
#        does not accept it as a parameter;
#      - a protected operation's x-permission is not declared in the
#        top-level x-permissions map, or a declared permission names a role
#        not in `roles` below;
#      - x-agent-authorization is missing or not path, each, filter or none,
#        an operation with {agentId} in its path does not use path, or one
#        that takes the agentId query does not use each.
#   3. api/tools/check-fixtures.sh checks the fixtures and the legacy route
#      map against the bundled document (only when linting api/openapi.yaml).
#
# Usage: api/tools/lint.sh [file]   (default: api/openapi.yaml)
# Exit status: 0 clean, 1 lint or convention failure, 2 setup problem.
# Needs bash, Python 3, Node 24 or later and pnpm 12.
set -euo pipefail

redocly='@redocly/cli@2.92.0'
node_floor=24
pnpm_major=12

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
spec="${1:-$root/api/openapi.yaml}"
config="$root/api/redocly.yaml"

setup_error() {
	echo "lint: $*" >&2
	exit 2
}

if [ ! -f "$spec" ]; then
	echo "lint: $spec does not exist" >&2
	exit 1
fi
command -v python3 >/dev/null 2>&1 || setup_error "python3 is required"
command -v node >/dev/null 2>&1 || setup_error "Node.js $node_floor or later is required"
command -v pnpm >/dev/null 2>&1 || setup_error "pnpm $pnpm_major is required"
v="$(node --version)"
v="${v#v}"
[ "${v%%.*}" -ge "$node_floor" ] 2>/dev/null || setup_error "Node.js $v is below the floor $node_floor"
v="$(pnpm --version)"
[[ $v =~ ^$pnpm_major\.[0-9]+\.[0-9]+$ ]] || setup_error "pnpm $v is not a pnpm $pnpm_major release"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# Usage data and update checks stay off: nothing but the package download
# leaves the machine.
redocly() {
	REDOCLY_TELEMETRY=off REDOCLY_SDK_TELEMETRY=off DO_NOT_TRACK=1 \
		REDOCLY_SUPPRESS_UPDATE_NOTICE=true REDOCLY_SUPPRESS_NOTIFICATIONS=true \
		pnpm --silent --package="$redocly" dlx redocly "$@"
}

echo "== redocly lint ($redocly)"
redocly lint --config "$config" "$spec"

echo "== conventions"
redocly bundle --config "$config" --ext json -o "$tmp/openapi.json" "$spec" >"$tmp/bundle.log" 2>&1 ||
	{
		cat "$tmp/bundle.log" >&2
		exit 1
	}

python3 -I - "$tmp/openapi.json" <<'PY'
import json
import re
import sys

with open(sys.argv[1], encoding="utf-8") as f:
    doc = json.load(f)
problems = []

shared = {
    "schemas": ["Error", "ErrorCode", "RequestId", "Cursor", "NextCursor", "Page",
                "Timestamp", "DurationMs", "SizeBytes"],
    "parameters": ["RequestIdHeader", "CursorQuery", "LimitQuery"],
    "headers": ["XRequestId", "RetryAfter"],
    "responses": ["BadRequest", "Unauthorized", "Forbidden", "NotFound", "Conflict",
                  "UnprocessableEntity", "TooManyRequests", "InternalError", "BadGateway",
                  "ServiceUnavailable", "GatewayTimeout"],
    "securitySchemes": ["session", "apiToken", "agentToken"],
}
methods = ["get", "put", "post", "delete", "options", "head", "patch", "trace"]
roles = {"viewer", "operator", "admin"}
agent_authorization = {"path", "each", "filter", "none"}
permission_re = re.compile(r"^(public|[a-z][a-z0-9-]*:[a-z][a-z0-9-]*)$")
operation_id_re = re.compile(r"^[a-z][A-Za-z0-9]*$")

if not str(doc.get("openapi", "")).startswith("3.1."):
    problems.append(f"openapi is {doc.get('openapi')!r}, not 3.1.x")
if not doc.get("info", {}).get("version"):
    problems.append("info.version is empty")
servers = doc.get("servers") or [{}]
if not str(servers[0].get("url", "")).endswith("/api/v1"):
    problems.append("the first server URL does not end in /api/v1")

components = doc.get("components", {})
for kind, names in shared.items():
    for name in names:
        if name not in components.get(kind, {}):
            problems.append(f"shared component components.{kind}.{name} is missing")
timeout_classes = doc.get("x-timeout-classes") or {}
if not timeout_classes:
    problems.append("x-timeout-classes is missing")
declared = doc.get("x-permissions") or {}
if not declared:
    problems.append("x-permissions is missing")
for name, entry in declared.items():
    if not permission_re.match(name) or name == "public":
        problems.append(f"x-permissions.{name}: not resource:action")
    if not isinstance(entry, dict) or not entry.get("description"):
        problems.append(f"x-permissions.{name}: has no description")
        continue
    unknown_roles = sorted(set(entry.get("roles") or []) - roles)
    if not isinstance(entry.get("roles"), list) or unknown_roles:
        problems.append(f"x-permissions.{name}: roles must be a list of {sorted(roles)}")


def resolve(node):
    """Follows a local $ref; returns {} when it points nowhere."""
    ref = node.get("$ref") if isinstance(node, dict) else None
    if not ref:
        return node if isinstance(node, dict) else {}
    target = doc
    for part in ref.removeprefix("#/").split("/"):
        target = target.get(part, {}) if isinstance(target, dict) else {}
    return target


def sends_request_id(response):
    return any(name.lower() == "x-request-id" for name in resolve(response).get("headers", {}))


operations = 0
for path, item in (doc.get("paths") or {}).items():
    shared_params = item.get("parameters", [])
    for method in methods:
        op = item.get(method)
        if op is None:
            continue
        operations += 1
        where = f"{method.upper()} {path}"
        op_id = op.get("operationId")
        if not isinstance(op_id, str) or not operation_id_re.match(op_id):
            problems.append(f"{where}: operationId {op_id!r} is missing or not lowerCamelCase")
        permission = op.get("x-permission")
        if not isinstance(permission, str) or not permission_re.match(permission):
            problems.append(f"{where}: x-permission {permission!r} is missing or not resource:action or public")
        if isinstance(permission, str) and permission != "public" and permission not in declared:
            problems.append(f"{where}: x-permission {permission!r} is not declared in x-permissions")
        timeout_class = op.get("x-timeout-class")
        if not isinstance(timeout_class, str) or timeout_class not in timeout_classes:
            problems.append(f"{where}: x-timeout-class {timeout_class!r} is not one of {sorted(timeout_classes)}")
        if "security" not in op:
            problems.append(f"{where}: has no security list of its own")
        security = op.get("security") or []
        public = permission == "public"
        named = sorted({name for requirement in security for name in requirement})
        if public and named:
            problems.append(f"{where}: is public but names security schemes {named}")
        if not public and not named:
            problems.append(f"{where}: is protected but its security list is empty")
        if not public and any(requirement == {} for requirement in security):
            problems.append(f"{where}: is protected but allows anonymous access ({{}} in security)")
        params = [resolve(p) for p in shared_params + op.get("parameters", [])]
        if not any(p.get("in") == "header" and str(p.get("name", "")).lower() == "x-request-id" for p in params):
            problems.append(f"{where}: does not accept the X-Request-Id header")
        scope = op.get("x-agent-authorization")
        if scope not in agent_authorization:
            problems.append(f"{where}: x-agent-authorization {scope!r} is not one of {sorted(agent_authorization)}")
        elif "{agentId}" in path and scope != "path":
            problems.append(f"{where}: has {{agentId}} in its path but x-agent-authorization is {scope!r}, not path")
        elif "{agentId}" not in path and any(p.get("in") == "query" and p.get("name") == "agentId" for p in params) and scope != "each":
            problems.append(f"{where}: takes the agentId query but x-agent-authorization is {scope!r}, not each")
        responses = op.get("responses", {})
        if "500" not in responses:
            problems.append(f"{where}: does not answer 500")
        if not any(str(code)[0] in "23" for code in responses):
            problems.append(f"{where}: has no success (2xx) or redirect (3xx) answer")
        if not public:
            for status in ("401", "403"):
                if status not in responses:
                    problems.append(f"{where}: is protected but does not answer {status}")
        for status, response in responses.items():
            if str(status)[:1] in ("4", "5"):
                if not str(response.get("$ref", "")).startswith("#/components/responses/"):
                    problems.append(f"{where}: error response {status} is not a $ref into #/components/responses")
            if not sends_request_id(response):
                problems.append(f"{where}: response {status} does not send X-Request-Id")

if operations == 0:
    problems.append("the document has no operations")

for problem in problems:
    print(f"  {problem}")
if problems:
    print(f"conventions: {len(problems)} problem(s) in {operations} operation(s)")
    sys.exit(1)
print(f"conventions: ok, {operations} operation(s)")
PY

if [ "$spec" -ef "$root/api/openapi.yaml" ]; then
	echo "== fixtures"
	"$root/api/tools/check-fixtures.sh" --bundle "$tmp/openapi.json"
fi
