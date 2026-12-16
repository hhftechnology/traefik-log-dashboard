#!/usr/bin/env bash
# Checks api/legacy-routes.yaml against the routes the v3 source declares.
#
# It reads the routes from:
#   dashboard/server/index.ts and the routers it mounts (dashboard/server/routes/*.ts):
#     app.<method>(...), app.use('<prefix>', <router>), router.<method>(...),
#     router.use(<basePath>) over a proxyPaths list, and the static mounts
#   agent/cmd/agent/main.go: mux.HandleFunc("<path>", ...)
#   cli/**/*.go: fmt.Sprintf("%s/api/...") request URLs
#   dashboard/src/**/*.ts(x) (not tests, not utils/demo.ts): "/api/..." literals
#   dashboard/server/routes/mobile.test.ts: it('<case>') names
#
# It fails when a declared route has no entry, an entry lacks a required field
# or a disposition, an entry names a route the source no longer declares (unless
# it is marked match: manual with a reason), a CLI or web call has no entry that
# lists that consumer, or a mobile test case is not mapped to a planned test.
#
# Usage: api/tools/check-legacy-routes.sh [--list]
#   --list  print the routes read from the source and exit 0
# Exit status: 0 the map is complete, 1 it is not, 2 usage or setup error.
# Needs bash, Python 3 and PyYAML.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
mode=check
case "${1:-}" in
'') ;;
--list) mode=list ;;
*)
	echo "usage: $0 [--list]" >&2
	exit 2
	;;
esac

if ! command -v python3 >/dev/null 2>&1; then
	echo "check-legacy-routes: python3 is required." >&2
	exit 2
fi
if ! python3 -I -c 'import yaml' >/dev/null 2>&1; then
	echo "check-legacy-routes: PyYAML is required (python3 -m pip install pyyaml)." >&2
	exit 2
fi

exec python3 -I - "$root" "$mode" <<'PY'
import os
import re
import sys

import yaml

root, mode = sys.argv[1], sys.argv[2]
MAP = os.path.join(root, "api", "legacy-routes.yaml")
MOBILE_TESTS = "dashboard/server/routes/mobile.test.ts"
METHODS = ("get", "post", "put", "patch", "delete", "options", "head", "all")
REQUIRED = ("id", "method", "path", "service", "source", "auth", "consumers",
            "features", "responses", "disposition")
CONSUMERS = {"web", "web-direct", "mobile", "mobile-unused", "cli", "scheduler",
             "dashboard-server", "probes", "browser", "none"}
DISPOSITIONS = {"replace", "retire", "keep"}


def read(rel):
    with open(os.path.join(root, rel), encoding="utf-8") as fh:
        return fh.read()


def line_of(text, index):
    return text.count("\n", 0, index) + 1


def join(prefix, sub):
    if sub in ("", "/"):
        return prefix or "/"
    return (prefix.rstrip("/") + "/" + sub.lstrip("/")) if prefix else sub


def dashboard_routes():
    found = []
    index_rel = "dashboard/server/index.ts"
    index = read(index_rel)
    imports = {}
    for m in re.finditer(r"""import\s+(\w+)(?:\s*,\s*\{[^}]*\})?\s+from\s+['"]\./routes/(\w+)['"]""", index):
        imports[m.group(1)] = "dashboard/server/routes/%s.ts" % m.group(2)
    for m in re.finditer(r"""\bapp\.(%s)\(\s*['"]([^'"]+)['"]""" % "|".join(METHODS), index):
        found.append(("dashboard", m.group(1).upper(), m.group(2),
                      "%s:%d" % (index_rel, line_of(index, m.start()))))
    for m in re.finditer(r"\bapp\.use\(([^;]*?)\);", index, re.S):
        args = m.group(1)
        where = "%s:%d" % (index_rel, line_of(index, m.start()))
        prefix_m = re.match(r"""\s*['"]([^'"]+)['"]\s*,""", args)
        prefix = prefix_m.group(1) if prefix_m else ""
        if "express.static" in args:
            found.append(("dashboard", "GET", join(prefix, "*") if prefix else "/<static file>", where))
            continue
        names = [n for n in re.findall(r"\b(\w+)\s*$", args.strip()) if n in imports]
        if not names:
            continue
        rel = imports[names[0]]
        src = read(rel)
        for r in re.finditer(r"""\brouter\.(%s)\(\s*['"]([^'"]+)['"]""" % "|".join(METHODS), src):
            found.append(("dashboard", r.group(1).upper(), join(prefix, r.group(2)),
                          "%s:%d" % (rel, line_of(src, r.start()))))
        pp = re.search(r"const\s+proxyPaths\s*=\s*\[([^\]]*)\]", src)
        loop = re.search(r"\brouter\.use\(\s*basePath\b", src)
        if pp and loop:
            for base in re.findall(r"""['"]([^'"]+)['"]""", pp.group(1)):
                found.append(("dashboard", "ANY", join(prefix, base + "/*"),
                              "%s:%d" % (rel, line_of(src, loop.start()))))
    return found


def agent_routes():
    rel = "agent/cmd/agent/main.go"
    src = read(rel)
    seen = {}
    for m in re.finditer(r'\bmux\.HandleFunc\(\s*"([^"]+)"', src):
        seen.setdefault(m.group(1), []).append(str(line_of(src, m.start())))
    return [("agent", "ANY", path, "%s:%s" % (rel, ",".join(lines))) for path, lines in seen.items()]


def go_files(top):
    for base, dirs, files in os.walk(os.path.join(root, top)):
        dirs[:] = [d for d in dirs if not d.startswith(".")]
        for name in sorted(files):
            if name.endswith(".go") and not name.endswith("_test.go"):
                yield os.path.relpath(os.path.join(base, name), root)


def cli_calls():
    calls = []
    for rel in go_files("cli"):
        src = read(rel)
        for m in re.finditer(r'Sprintf\(\s*"%s(/api/[^"?%]*)', src):
            calls.append((m.group(1), "%s:%d" % (rel, line_of(src, m.start()))))
    return calls


def web_calls():
    calls = []
    top = os.path.join(root, "dashboard", "src")
    for base, dirs, files in os.walk(top):
        dirs[:] = [d for d in dirs if d not in ("node_modules",) and not d.startswith(".")]
        for name in sorted(files):
            if not name.endswith((".ts", ".tsx")) or ".test." in name or ".spec." in name:
                continue
            rel = os.path.relpath(os.path.join(base, name), root)
            if rel == "dashboard/src/utils/demo.ts":
                continue
            src = read(rel)
            for m in re.finditer(r"""['"`]((?:\$\{[^}]*\})?/api/[^'"`]*)['"`]""", src):
                raw = m.group(1)
                path = re.sub(r"^\$\{[^}]*\}", "", raw)
                path = re.split(r"[?]|\$\{", path)[0].rstrip("/")
                calls.append((path, rel, "%s:%d" % (rel, line_of(src, m.start()))))
    return calls


def mobile_cases():
    src = read(MOBILE_TESTS)
    return [m.group(1) for m in re.finditer(r"""\bit\(\s*['"]([^'"]+)['"]""", src)]


declared = dashboard_routes() + agent_routes()
if mode == "list":
    for service, method, path, where in declared:
        print("%-9s %-6s %-40s %s" % (service, method, path, where))
    for path, where in cli_calls():
        print("cli-call  %-6s %-40s %s" % ("GET", path, where))
    for path, _, where in web_calls():
        print("web-call  %-6s %-40s %s" % ("", path, where))
    sys.exit(0)

problems = []
if not os.path.exists(MAP):
    print("check-legacy-routes: %s does not exist." % os.path.relpath(MAP, root))
    print("check-legacy-routes: %d routes in the source have no entry:" % len(declared))
    for service, method, path, where in declared:
        print("  missing  %-9s %-6s %-40s %s" % (service, method, path, where))
    sys.exit(1)

with open(MAP, encoding="utf-8") as fh:
    doc = yaml.safe_load(fh) or {}
entries = doc.get("routes") or []
ids = set()
for e in entries:
    rid = e.get("id", "<no id>")
    if rid in ids:
        problems.append("%s: id used twice" % rid)
    ids.add(rid)
    for key in REQUIRED:
        if e.get(key) in (None, "", []):
            problems.append("%s: missing %s" % (rid, key))
    for c in e.get("consumers") or []:
        if c not in CONSUMERS:
            problems.append("%s: unknown consumer %r" % (rid, c))
    disp = e.get("disposition")
    if disp not in DISPOSITIONS:
        problems.append("%s: disposition must be one of %s" % (rid, sorted(DISPOSITIONS)))
    elif disp == "replace":
        rep = e.get("replacement") or {}
        if not rep.get("operation") or not rep.get("owner"):
            problems.append("%s: replace needs replacement.operation and replacement.owner" % rid)
    elif disp == "retire":
        if not e.get("retire_reason") or not e.get("decision"):
            problems.append("%s: retire needs retire_reason and decision" % rid)
    elif disp == "keep":
        if not e.get("keep_reason"):
            problems.append("%s: keep needs keep_reason" % rid)


def key(service, method, path):
    return (service, path) if method == "ANY" or service == "agent" else (service, method, path)


by_key = {}
for e in entries:
    k = key(e.get("service"), e.get("match_method", e.get("method")), e.get("path"))
    by_key.setdefault(k, []).append(e)

matched = set()
for service, method, path, where in declared:
    hits = by_key.get(key(service, method, path), [])
    if not hits:
        problems.append("missing entry: %s %s %s (%s)" % (service, method, path, where))
    for e in hits:
        matched.add(e.get("id"))
for e in entries:
    if e.get("id") in matched:
        continue
    if e.get("match") == "manual" and e.get("manual_reason"):
        continue
    problems.append("%s: %s %s %s is not declared in the source" % (
        e.get("id"), e.get("service"), e.get("method"), e.get("path")))


def resolves(path, consumers_wanted):
    for e in entries:
        p = e.get("path") or ""
        ok = p == path or (p.endswith("/*") and path.startswith(p[:-1]))
        if ok and set(e.get("consumers") or []) & consumers_wanted:
            return True
    return False


for path, where in cli_calls():
    if not resolves(path, {"cli"}):
        problems.append("cli call %s (%s) has no entry listing consumer cli" % (path, where))

skips = set()
for item in doc.get("not_calls") or []:
    skips.add((item.get("file"), item.get("literal")))
for path, rel, where in web_calls():
    if (rel, path) in skips:
        continue
    if not resolves(path, {"web", "web-direct"}):
        problems.append("web literal %s (%s) has no entry listing consumer web or web-direct" % (path, where))

mapped = {t.get("case"): t for t in doc.get("tests") or []}
for case in mobile_cases():
    t = mapped.get(case)
    if not t or not t.get("maps_to"):
        problems.append("mobile test %r is not mapped to a planned v4 test" % case)

if not (doc.get("streams") or {}).get("comparison"):
    problems.append("streams.comparison is missing")
issues = {i.get("issue"): i for i in doc.get("issues") or []}
for number in (144, 153):
    if not (issues.get(number) or {}).get("disposition"):
        problems.append("issue #%d has no disposition" % number)

if problems:
    print("check-legacy-routes: %d problems" % len(problems))
    for p in problems:
        print("  " + p)
    sys.exit(1)

counts = {}
for e in entries:
    counts[e["disposition"]] = counts.get(e["disposition"], 0) + 1
print("check-legacy-routes: ok, %d source routes, %d entries (replace %d, retire %d, keep %d), "
      "%d cli calls, %d web literals, %d mobile test cases mapped" % (
          len(declared), len(entries), counts.get("replace", 0), counts.get("retire", 0),
          counts.get("keep", 0), len(cli_calls()), len(web_calls()), len(mobile_cases())))
PY
