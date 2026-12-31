#!/usr/bin/env bash
# Checks the API fixtures and the legacy route map against the v1 contract.
#
# It fails when:
#   - a replace entry in api/legacy-routes.yaml has no replacement.operationId,
#     or names one the contract does not define (an entry marked
#     `pending: <packet>` is listed as pending instead, and fails once the
#     operation exists so the marker gets removed);
#   - an operation has no `valid` fixture, or a protected operation has no
#     `unauthorized` fixture;
#   - a fixture directory names no operation, or a fixture file is not
#     api/fixtures/<operationId>/<case>.json;
#   - a fixture's method, path or query does not fit its operation, its status
#     is not one the operation answers, its body does not validate against the
#     schema of that answer, or its request body does not validate (unless the
#     fixture sets "requestValid": false);
#   - a protected operation's fixture sends no credential, or the
#     `unauthorized` one sends one (unless it sets "credentialRejected": true);
#     the `unauthorized`, `forbidden*` and `validation-error` cases do not
#     answer 401, 403 and 400 or 422; an error body's code does not match its
#     status;
#   - a response schema shows a secret: a property named like a password,
#     token, secret or webhook URL that is not writeOnly (a credential the
#     response issues and never shows again is readOnly with x-show-once:
#     true instead), or a writeOnly property appears in a response fixture;
#   - a schema uses a keyword the validator here does not implement.
#
# The validator implements the JSON Schema subset the contract uses, so it
# needs nothing beyond Python 3 and PyYAML. Unknown keywords fail instead of
# passing silently.
#
# Usage: api/tools/check-fixtures.sh [--bundle <bundled openapi.json>]
#   Without --bundle the contract is bundled with the Redocly CLI that
#   api/tools/lint.sh pins (needs Node 24 and pnpm 12).
# Exit status: 0 clean, 1 a check failed, 2 setup problem.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
redocly='@redocly/cli@2.92.0'
bundle=''
case "${1:-}" in
'') ;;
--bundle)
	bundle="${2:?--bundle needs a file}"
	;;
*)
	echo "usage: $0 [--bundle <openapi.json>]" >&2
	exit 2
	;;
esac

command -v python3 >/dev/null 2>&1 || {
	echo "check-fixtures: python3 is required" >&2
	exit 2
}
if ! python3 -I -c 'import yaml' >/dev/null 2>&1; then
	echo "check-fixtures: PyYAML is required in the system Python (for example the python3-yaml package)" >&2
	exit 2
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
if [ -z "$bundle" ]; then
	command -v pnpm >/dev/null 2>&1 || {
		echo "check-fixtures: pnpm is required to bundle the contract" >&2
		exit 2
	}
	REDOCLY_TELEMETRY=off REDOCLY_SDK_TELEMETRY=off DO_NOT_TRACK=1 \
		REDOCLY_SUPPRESS_UPDATE_NOTICE=true REDOCLY_SUPPRESS_NOTIFICATIONS=true \
		pnpm --silent --package="$redocly" dlx redocly bundle --config "$root/api/redocly.yaml" \
		--ext json -o "$tmp/openapi.json" "$root/api/openapi.yaml" >"$tmp/bundle.log" 2>&1 || {
		cat "$tmp/bundle.log" >&2
		exit 1
	}
	bundle="$tmp/openapi.json"
fi

python3 -I - "$root" "$bundle" <<'PY'
import json
import os
import re
import sys

import yaml

root, bundle_path = sys.argv[1], sys.argv[2]
with open(bundle_path, encoding="utf-8") as f:
    doc = json.load(f)
problems = []
pending = []
methods = ["get", "put", "post", "delete", "patch"]
base = "/api/v1"
codes_by_status = {
    400: {"bad_request", "validation_failed", "cursor_invalid"},
    401: {"unauthorized", "second_factor_invalid", "sign_in_expired"},
    403: {"forbidden", "setup_required"},
    404: {"not_found"},
    409: {"conflict", "cursor_expired", "setup_completed", "alert_run_in_progress", "update_checks_off"},
    422: {"validation_failed"},
    429: {"rate_limited"},
    500: {"internal"},
    502: {"agent_unreachable", "agent_incompatible"},
    503: {"unavailable"},
    504: {"gateway_timeout"},
}
credential_headers = {"cookie", "x-api-key", "authorization"}
secret_name = re.compile(r"(password|secret|token|webhookurl|apikey|totpcode)$", re.I)


def resolve(node):
    hops = 0
    while isinstance(node, dict) and "$ref" in node:
        target = doc
        for part in node["$ref"].removeprefix("#/").split("/"):
            part = part.replace("~1", "/").replace("~0", "~")
            target = target.get(part, {}) if isinstance(target, dict) else {}
        node = target
        hops += 1
        if hops > 50:
            return {}
    return node if isinstance(node, dict) else {}


# ------------------------------------------------------------------ validator
annotations = {"description", "examples", "title", "format", "default", "readOnly", "writeOnly",
               "deprecated", "$comment"}
implemented = {"$ref", "type", "enum", "const", "required", "properties", "additionalProperties",
               "items", "minItems", "maxItems", "uniqueItems", "minimum", "maximum", "minLength",
               "maxLength", "pattern", "oneOf", "anyOf", "allOf", "minProperties", "maxProperties"}
date_time = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$")


def type_ok(value, t):
    return {
        "null": value is None,
        "boolean": isinstance(value, bool),
        "integer": isinstance(value, int) and not isinstance(value, bool),
        "number": isinstance(value, (int, float)) and not isinstance(value, bool),
        "string": isinstance(value, str),
        "array": isinstance(value, list),
        "object": isinstance(value, dict),
    }.get(t, False)


def flags_of(schema):
    return resolve(schema) if isinstance(schema, dict) and "$ref" in schema else schema


def validate(value, schema, where, errors, mode):
    """Collects errors; mode is 'request' or 'response'."""
    if isinstance(schema, bool):
        if not schema:
            errors.append(f"{where}: no value is allowed here")
        return
    if "$ref" in schema:
        validate(value, resolve({"$ref": schema["$ref"]}), where, errors, mode)
        rest = {k: v for k, v in schema.items() if k != "$ref" and k not in annotations}
        if rest:
            validate(value, rest, where, errors, mode)
        return
    unknown = {k for k in schema if k not in implemented and k not in annotations and not k.startswith("x-")}
    if unknown:
        errors.append(f"{where}: schema keyword(s) {sorted(unknown)} not supported by the checker")
    t = schema.get("type")
    if t is not None:
        types = t if isinstance(t, list) else [t]
        if not any(type_ok(value, x) for x in types):
            errors.append(f"{where}: {json.dumps(value)[:60]} is not of type {t}")
            return
    if "const" in schema and value != schema["const"]:
        errors.append(f"{where}: must be {schema['const']!r}")
    if "enum" in schema and value not in schema["enum"]:
        errors.append(f"{where}: {value!r} is not one of {schema['enum']}")
    if isinstance(value, str):
        if "pattern" in schema and not re.search(schema["pattern"], value):
            errors.append(f"{where}: {value!r} does not match {schema['pattern']}")
        if "minLength" in schema and len(value) < schema["minLength"]:
            errors.append(f"{where}: shorter than {schema['minLength']}")
        if "maxLength" in schema and len(value) > schema["maxLength"]:
            errors.append(f"{where}: longer than {schema['maxLength']}")
        if schema.get("format") == "date-time" and not date_time.match(value):
            errors.append(f"{where}: {value!r} is not a date-time")
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        if "minimum" in schema and value < schema["minimum"]:
            errors.append(f"{where}: below {schema['minimum']}")
        if "maximum" in schema and value > schema["maximum"]:
            errors.append(f"{where}: above {schema['maximum']}")
    if isinstance(value, list):
        if "minItems" in schema and len(value) < schema["minItems"]:
            errors.append(f"{where}: fewer than {schema['minItems']} items")
        if "maxItems" in schema and len(value) > schema["maxItems"]:
            errors.append(f"{where}: more than {schema['maxItems']} items")
        if schema.get("uniqueItems") and len({json.dumps(v, sort_keys=True) for v in value}) != len(value):
            errors.append(f"{where}: items are not unique")
        if "items" in schema:
            for i, item in enumerate(value):
                validate(item, schema["items"], f"{where}[{i}]", errors, mode)
    if isinstance(value, dict):
        props = schema.get("properties", {})
        for name in schema.get("required", []):
            if name not in value:
                errors.append(f"{where}: missing required {name!r}")
        if "minProperties" in schema and len(value) < schema["minProperties"]:
            errors.append(f"{where}: fewer than {schema['minProperties']} properties")
        if "maxProperties" in schema and len(value) > schema["maxProperties"]:
            errors.append(f"{where}: more than {schema['maxProperties']} properties")
        extra = schema.get("additionalProperties", True)
        for name, item in value.items():
            if name in props:
                flags = flags_of(props[name])
                if mode == "response" and flags.get("writeOnly"):
                    errors.append(f"{where}.{name}: writeOnly property appears in a response")
                if mode == "request" and flags.get("readOnly"):
                    errors.append(f"{where}.{name}: readOnly property appears in a request")
                validate(item, props[name], f"{where}.{name}", errors, mode)
            elif extra is False:
                errors.append(f"{where}: unexpected property {name!r}")
            elif isinstance(extra, dict):
                validate(item, extra, f"{where}.{name}", errors, mode)
    for sub in schema.get("allOf", []):
        validate(value, sub, where, errors, mode)
    for key in ("oneOf", "anyOf"):
        subs = schema.get(key)
        if not subs:
            continue
        passing, first = 0, None
        for sub in subs:
            errs = []
            validate(value, sub, where, errs, mode)
            if not errs:
                passing += 1
            elif first is None:
                first = errs[0]
        if passing == 0:
            errors.append(f"{where}: matches none of {key}" + (f" (first: {first})" if first else ""))
        elif key == "oneOf" and passing > 1:
            errors.append(f"{where}: matches more than one oneOf branch")


# ------------------------------------------------------------------ operations
operations = {}
for path, item in (doc.get("paths") or {}).items():
    for method in methods:
        op = item.get(method)
        if op is None:
            continue
        params = [resolve(p) for p in item.get("parameters", []) + op.get("parameters", [])]
        operations[op.get("operationId")] = {"path": path, "method": method, "op": op, "params": params}


def path_matches(template, actual):
    pattern = "^" + re.sub(r"\\\{[A-Za-z]+\\\}", "[^/?]+", re.escape(base + template)) + "$"
    return re.match(pattern, actual) is not None


# ------------------------------------------------------------------ secrets
reported = set()


def scan_secrets(schema, where, seen):
    if not isinstance(schema, dict):
        return
    if "$ref" in schema:
        ref = schema["$ref"]
        if ref in seen:
            return
        scan_secrets(resolve(schema), ref.rsplit("/", 1)[-1], seen | {ref})
        return
    for name, sub in schema.get("properties", {}).items():
        # A credential issued in this very response and never shown again
        # is marked readOnly with x-show-once: true.
        shown_once = flags_of(sub).get("readOnly") and resolve(sub).get("x-show-once") is True
        if secret_name.search(name) and not flags_of(sub).get("writeOnly") and not shown_once and (where, name) not in reported:
            reported.add((where, name))
            problems.append(f"schema {where}.{name}: looks like a secret but is not writeOnly")
        scan_secrets(sub, f"{where}.{name}", seen)
    for key in ("items", "additionalProperties"):
        scan_secrets(schema.get(key), where, seen)
    for key in ("oneOf", "anyOf", "allOf"):
        for sub in schema.get(key, []):
            scan_secrets(sub, where, seen)


for op_id, info in operations.items():
    for status, response in info["op"].get("responses", {}).items():
        for body in resolve(response).get("content", {}).values():
            if "schema" in body:
                scan_secrets(body["schema"], f"{op_id} {status}", set())

# ------------------------------------------------------------------ legacy routes
with open(os.path.join(root, "api", "legacy-routes.yaml"), encoding="utf-8") as f:
    legacy = yaml.safe_load(f)
mapped = 0
for entry in legacy.get("routes", []):
    if entry.get("disposition") != "replace":
        continue
    replacement = entry.get("replacement") or {}
    op_id = replacement.get("operationId")
    marker = replacement.get("pending")
    if not op_id:
        problems.append(f"legacy {entry.get('id')}: replacement has no operationId")
    elif op_id not in operations:
        if marker:
            pending.append(f"legacy {entry.get('id')}: {op_id} is specified by {marker}")
        else:
            problems.append(f"legacy {entry.get('id')}: operationId {op_id} is not in the contract")
    elif marker:
        problems.append(f"legacy {entry.get('id')}: {op_id} now exists; remove its pending marker")
    else:
        mapped += 1

# ------------------------------------------------------------------ fixtures
fixtures_root = os.path.join(root, "api", "fixtures")
case_re = re.compile(r"^[a-z0-9][a-z0-9-]*\.json$")
fixture_count = 0
if os.path.isdir(fixtures_root):
    for name in sorted(os.listdir(fixtures_root)):
        if name in ("README.md", "stream"):
            continue
        if not os.path.isdir(os.path.join(fixtures_root, name)):
            problems.append(f"fixtures/{name}: not a directory named after an operation")
        elif name not in operations:
            problems.append(f"fixtures/{name}: no operation with this operationId")

for op_id, info in sorted(operations.items()):
    op = info["op"]
    public = op.get("x-permission") == "public"
    folder = os.path.join(fixtures_root, op_id)
    cases = sorted(os.listdir(folder)) if os.path.isdir(folder) else []
    if "valid.json" not in cases:
        problems.append(f"{op_id}: no valid fixture")
    if not public and "unauthorized.json" not in cases:
        problems.append(f"{op_id}: no unauthorized fixture")
    for case in cases:
        where = f"fixtures/{op_id}/{case}"
        if not case_re.match(case):
            problems.append(f"{where}: fixture files are named <case>.json in lower case")
            continue
        fixture_count += 1
        try:
            with open(os.path.join(folder, case), encoding="utf-8") as f:
                fx = json.load(f)
        except ValueError as exc:
            problems.append(f"{where}: not JSON ({exc})")
            continue
        req, res = fx.get("request") or {}, fx.get("response") or {}
        request_valid = fx.get("requestValid", True)
        if not fx.get("description"):
            problems.append(f"{where}: no description")
        if str(req.get("method", "")).lower() != info["method"]:
            problems.append(f"{where}: method {req.get('method')!r} is not {info['method'].upper()}")
        if not path_matches(info["path"], str(req.get("path", ""))):
            problems.append(f"{where}: path {req.get('path')!r} does not fit {base}{info['path']}")
        query_params = {p.get("name"): p for p in info["params"] if p.get("in") == "query"}
        for key, value in (req.get("query") or {}).items():
            if key not in query_params:
                problems.append(f"{where}: query {key!r} is not a parameter of {op_id}")
                continue
            if not request_valid:
                continue
            errs = []
            schema = query_params[key].get("schema", {})
            target = resolve(schema) if "$ref" in schema else schema
            if target.get("type") == "array":
                validate(value if isinstance(value, list) else [value], schema, f"{where} query.{key}", errs, "request")
            else:
                validate(value, schema, f"{where} query.{key}", errs, "request")
            problems.extend(errs)
        headers = {k.lower(): v for k, v in (req.get("headers") or {}).items()}
        has_credential = bool(credential_headers & set(headers))
        if not public:
            if case == "unauthorized.json" and has_credential and not fx.get("credentialRejected"):
                problems.append(f"{where}: sends a credential (set credentialRejected for a rejected one)")
            if case != "unauthorized.json" and not has_credential:
                problems.append(f"{where}: protected operation but the request sends no credential")
        body_spec = resolve(op.get("requestBody", {}))
        if "body" in req:
            media = next(iter(body_spec.get("content") or {}), None)
            if media is None:
                problems.append(f"{where}: request body, but {op_id} takes none")
            elif request_valid:
                errs = []
                validate(req["body"], body_spec["content"][media].get("schema", {}), f"{where} request", errs, "request")
                problems.extend(errs)
        elif body_spec.get("required") and request_valid and case != "unauthorized.json":
            problems.append(f"{where}: {op_id} requires a request body")
        status = res.get("status")
        responses = op.get("responses", {})
        if str(status) not in responses:
            problems.append(f"{where}: status {status!r} is not an answer of {op_id}")
            continue
        expected = {"unauthorized.json": {401}, "validation-error.json": {400, 422}}.get(case)
        if case.startswith("forbidden"):
            expected = {403}
        if expected and status not in expected:
            problems.append(f"{where}: this case answers {sorted(expected)}, not {status}")
        content = resolve(responses[str(status)]).get("content", {})
        json_schema = next((c.get("schema") for m, c in content.items() if "json" in m), None)
        if "body" in res:
            if json_schema is None:
                problems.append(f"{where}: response body, but {op_id} {status} has no JSON content")
                continue
            errs = []
            validate(res["body"], json_schema, f"{where} response", errs, "response")
            problems.extend(errs)
            error_body = str(json_schema.get("$ref", "")).endswith("/schemas/Error")
            if error_body and isinstance(res["body"], dict) and status in codes_by_status:
                if res["body"].get("error") not in codes_by_status[status]:
                    problems.append(f"{where}: error code {res['body'].get('error')!r} does not belong to {status}")
        elif json_schema is not None:
            problems.append(f"{where}: {op_id} {status} has a JSON body but the fixture gives none")

for line in pending:
    print(f"  pending: {line}")
for problem in problems:
    print(f"  {problem}")
summary = (f"{len(operations)} operation(s), {fixture_count} fixture(s), "
           f"{mapped} legacy route(s) mapped, {len(pending)} pending")
if problems:
    print(f"fixtures: {len(problems)} problem(s); {summary}")
    sys.exit(1)
print(f"fixtures: ok, {summary}")
PY
