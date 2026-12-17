#!/usr/bin/env bash
# Checks that every v3 route in api/legacy-routes.yaml ends somewhere in v4.
#
# It fails when:
#   - a routes entry has no disposition of replace, retire or keep;
#   - a replace entry, or a documented_only entry, has no
#     replacement.operationId, names one api/openapi.yaml does not define, or
#     still carries a `pending: <change>` marker (the artifact the clients pin
#     must hold every replacement);
#   - its replacement.operation is an API v1 call ("METHOD /api/v1/...") whose
#     method or path (query left out) is not that operation's in the
#     contract;
#   - a retire entry has no retire_reason or decision, or a keep entry no
#     keep_reason.
#
# api/tools/check-fixtures.sh (run by lint.sh) checks the fixtures; this check
# is the route map gate the contract artifact relies on.
#
# Usage: api/tools/check-route-map.sh
# Exit status: 0 complete, 1 a route has no verified end, 2 setup error.
# Needs Python 3 and PyYAML in the system Python (python3 -I).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
command -v python3 >/dev/null 2>&1 || { echo "check-route-map: python3 is required." >&2; exit 2; }
python3 -I -c 'import yaml' >/dev/null 2>&1 || { echo "check-route-map: PyYAML is required in the system Python." >&2; exit 2; }

exec python3 -I - "$root" <<'PY'
import os
import re
import sys

import yaml

root = sys.argv[1]
METHODS = {"get", "put", "post", "delete", "options", "head", "patch", "trace"}


def load(rel):
    try:
        with open(os.path.join(root, rel), encoding="utf-8") as f:
            return yaml.safe_load(f)
    except (OSError, yaml.YAMLError) as err:
        print("check-route-map: cannot read %s: %s" % (rel, err), file=sys.stderr)
        sys.exit(2)


spec = load("api/openapi.yaml")
legacy = load("api/legacy-routes.yaml")
if not isinstance(spec, dict) or not isinstance(legacy, dict):
    print("check-route-map: api/openapi.yaml or api/legacy-routes.yaml is not a mapping", file=sys.stderr)
    sys.exit(2)

server = ""
servers = spec.get("servers") or []
if servers and isinstance(servers[0], dict):
    server = str(servers[0].get("url") or "").rstrip("/")
operations = {}
for path, item in (spec.get("paths") or {}).items():
    for method, op in (item or {}).items():
        if method in METHODS and isinstance(op, dict) and op.get("operationId"):
            operations[op["operationId"]] = (method.upper(), server + path)

problems = []
counts = {"replace": 0, "retire": 0, "keep": 0, "documented": 0}


def check_replacement(label, rep):
    if not isinstance(rep, dict):
        problems.append("%s: no replacement" % label)
        return
    op_id = rep.get("operationId")
    if not op_id:
        problems.append("%s: replacement has no operationId" % label)
        return
    if rep.get("pending"):
        problems.append("%s: replacement %s is still marked pending: %s" % (label, op_id, rep.get("pending")))
    if op_id not in operations:
        problems.append("%s: operationId %s is not in api/openapi.yaml" % (label, op_id))
        return
    operation = str(rep.get("operation") or "")
    m = re.match(r"^([A-Z]+) (\S+)", operation)
    if not operation:
        problems.append("%s: replacement has no operation" % label)
    elif m and server and (m.group(2) == server or m.group(2).startswith(server + "/")):
        want = operations[op_id]
        got = (m.group(1), m.group(2).split("?", 1)[0])
        if got != want:
            problems.append("%s: replacement.operation is %s %s, but %s is %s %s" % (
                label, got[0], got[1], op_id, want[0], want[1]))


ids = set()
for entry in legacy.get("routes") or []:
    rid = str(entry.get("id") or "(no id)")
    if rid in ids:
        problems.append("%s: id used twice" % rid)
    ids.add(rid)
    disposition = entry.get("disposition")
    if disposition == "replace":
        check_replacement(rid, entry.get("replacement"))
    elif disposition == "retire":
        if not str(entry.get("retire_reason") or "").strip():
            problems.append("%s: retired without a retire_reason" % rid)
        if not str(entry.get("decision") or "").strip():
            problems.append("%s: retired without a decision" % rid)
    elif disposition == "keep":
        if not str(entry.get("keep_reason") or "").strip():
            problems.append("%s: kept without a keep_reason" % rid)
    else:
        problems.append("%s: disposition must be replace, retire or keep, not %r" % (rid, disposition))
        continue
    counts[disposition] += 1

for entry in legacy.get("documented_only") or []:
    check_replacement("documented_only %s" % entry.get("path"), entry.get("replacement"))
    counts["documented"] += 1

if problems:
    print("check-route-map: %d problems" % len(problems))
    for p in problems:
        print("  " + p)
    sys.exit(1)
print("check-route-map: ok, %d routes (replace %d, retire %d, keep %d) and %d documented-only paths end in v4; "
      "%d operations in the contract" % (
          counts["replace"] + counts["retire"] + counts["keep"], counts["replace"], counts["retire"],
          counts["keep"], counts["documented"], len(operations)))
PY
