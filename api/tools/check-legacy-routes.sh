#!/usr/bin/env bash
# Checks api/legacy-routes.yaml against the routes the v3 source declares.
#
# It reads the routes from:
#   dashboard/server/index.ts and the routers it mounts (dashboard/server/routes/*.ts):
#     app.<method>(...), app.use(['<prefix>',] ... <router>), <router>.<method>(...),
#     <router>.use(basePath, ...) over a proxyPaths list, and the static mounts
#   agent/**/*.go (not tests): <mux>.Handle("<path>", ...) and <mux>.HandleFunc(...)
#   cli/**/*.go: fmt.Sprintf("%s/api/...") request URLs
#   dashboard/src/**/*.ts(x) (not tests, not utils/demo.ts): "/api/..." literals
#   dashboard/server/routes/mobile.test.ts: it('<case>') names
#
# The Express server (dashboard/server) was removed in v4 (T24.4). The map
# names it under retired_sources; its entries, and the mobile test cases
# mapped under tests, are then checked as written but no longer compared with
# the source, which is gone. A retired source that is back, or a missing
# source the map does not name as retired, fails.
#
# It fails when a declared route has no entry, a route call is written in a
# form the checker cannot read (so it cannot be skipped by accident), an entry
# lacks a required field or a disposition, an entry names a route the source no
# longer declares (unless it is marked match: manual with a reason), a CLI or
# web call has no entry that lists that consumer, a mobile test case is not
# mapped, or a mapped test case or skipped web literal no longer exists.
#
# It does not see routes registered inside a helper function that receives
# the app (such as registerRoutes(app)), or web URLs built only from a
# constant (such as `${API_BASE}/import`), and it can misread JSX text that
# holds "/*" or "//" (such as <code>/*</code>); review those by hand.
#
# Usage: api/tools/check-legacy-routes.sh [--list]
#   --list  print the routes read from the source and exit 0
# Exit status: 0 the map is complete, 1 it is not, 2 usage or setup error.
# Needs bash, Python 3 and PyYAML in the system Python or the active virtual
# environment (the check runs python3 -I, which ignores user site-packages).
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
	echo "check-legacy-routes: PyYAML is required in the system Python (for example the python3-yaml package)" >&2
	echo "  or in an active virtual environment; a pip --user install is not seen." >&2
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
DASHBOARD_INDEX = "dashboard/server/index.ts"
METHODS = ("get", "post", "put", "patch", "delete", "options", "head", "all")
APP_IGNORED = ("listen", "set", "enable", "disable", "engine")
REQUIRED = ("id", "method", "path", "service", "source", "auth", "consumers",
            "features", "responses", "timeout_ms", "disposition")
CONSUMERS = {"web", "web-direct", "mobile", "mobile-unused", "cli", "scheduler",
             "dashboard-server", "probes", "browser", "none"}
DISPOSITIONS = {"replace", "retire", "keep"}
RESPONSE_START = re.compile(r"^(\d{3}|passthrough)\b")
IDENT = re.compile(r"^[A-Za-z_$][\w$]*$")
MIDDLEWARE_CALLS = re.compile(r"^(express\.(json|urlencoded|text|raw)|cors|helmet|compression|morgan|cookieParser)\(")
ID_FIELDS = {"routes": ("id", "method", "match_method", "path", "service", "match"),
             "tests": ("case", "maps_to"), "not_calls": ("file", "literal"), "issues": ("issue",)}


class SetupError(Exception):
    pass


def read(rel):
    try:
        with open(os.path.join(root, rel), encoding="utf-8") as fh:
            return fh.read()
    except OSError as err:
        raise SetupError("cannot read %s: %s" % (rel, err.strerror or err))


REGEX_BEFORE = set("(,=:[!&|?{};+-*%>~^")


def regex_end(text, i):
    """End of a TS regex literal starting at the / at i, or -1 when it is not one."""
    j, in_class = i + 1, False
    while j < len(text) and text[j] != "\n":
        ch = text[j]
        if ch == "\\":
            j += 2
            continue
        if ch == "[":
            in_class = True
        elif ch == "]":
            in_class = False
        elif ch in "'\"`":
            return -1  # a quote suggests division or JSX, not a regex
        elif ch == "/" and not in_class:
            return j + 1
        j += 1
    return -1


def blank_comments(text, lang="ts"):
    """Blank // and /* */ comments outside strings (and TS regex literals), keeping line numbers."""
    out, i, quote, n = [], 0, None, len(text)
    while i < n:
        ch = text[i]
        if quote:
            out.append(ch)
            raw = quote == "`" and lang == "go"
            if ch == "\\" and not raw and i + 1 < n:
                out.append(text[i + 1])
                i += 1
            elif ch == quote or (ch == "\n" and quote != "`"):
                quote = None
        elif text.startswith("/*", i):
            end = text.find("*/", i + 2)
            end = n if end < 0 else end + 2
            out.append("\n" * text.count("\n", i, end))
            i = end
            continue
        elif text.startswith("//", i):
            end = text.find("\n", i)
            i = n if end < 0 else end
            continue
        elif ch == "/" and lang == "ts" and text[i + 1:i + 2] != ">" and regex_starts(out):
            end = regex_end(text, i)
            if end > 0:
                out.append(text[i:end])
                i = end
                continue
            out.append(ch)
        else:
            if ch in "'\"`":
                quote = ch
            out.append(ch)
        i += 1
    return "".join(out)


def regex_starts(out):
    """Whether a / after the text in out starts a regex literal rather than a division."""
    k = 64
    while True:
        tail = "".join(out[-k:]).rstrip()
        if tail or k >= len(out):
            break
        k *= 4
    if not tail:
        return True
    if tail.endswith(("++", "--")):
        return False
    return tail[-1] in REGEX_BEFORE or re.search(r"\b(return|typeof|case|in|of)$", tail) is not None


def line_of(text, index):
    return text.count("\n", 0, index) + 1


def call_args(text, open_paren):
    """Return the text between the parenthesis at open_paren and its match."""
    depth, i, quote = 0, open_paren, None
    while i < len(text):
        ch = text[i]
        if quote:
            if ch == "\\":
                i += 1
            elif ch == quote:
                quote = None
        elif ch in "'\"`":
            quote = ch
        elif ch in "([{":
            depth += 1
        elif ch in ")]}":
            depth -= 1
            if depth == 0:
                return text[open_paren + 1:i]
        i += 1
    return text[open_paren + 1:]


def split_args(args):
    parts, depth, quote, start, i = [], 0, None, 0, 0
    while i < len(args):
        ch = args[i]
        if quote:
            if ch == "\\":
                i += 1
            elif ch == quote:
                quote = None
        elif ch in "'\"`":
            quote = ch
        elif ch in "([{":
            depth += 1
        elif ch in ")]}":
            depth -= 1
        elif ch == "," and depth == 0:
            parts.append(args[start:i].strip())
            start = i + 1
        i += 1
    tail = args[start:].strip()
    if tail:
        parts.append(tail)
    return parts


def literal(arg):
    """The value of a plain string literal, or None (template literals with ${} count as dynamic)."""
    m = re.fullmatch(r"""(['"`])(.*)\1""", arg.strip(), re.S)
    if not m or (m.group(1) == "`" and "${" in m.group(2)):
        return None
    return m.group(2)


def join(prefix, sub):
    if sub in ("", "/"):
        return prefix or "/"
    return (prefix.rstrip("/") + "/" + sub.lstrip("/")) if prefix else sub


def router_routes(rel, prefix, found, unparsed):
    src = blank_comments(read(rel))
    names = set(re.findall(
        r"\b(?:const|let|var)\s+(\w+)(?:\s*:\s*[\w.<>]+)?\s*=\s*(?:express\.)?Router\(", src))
    if not names:
        unparsed.append("%s: mounted file has no Router() declaration the checker reads" % rel)
        return
    pp = re.search(r"const\s+proxyPaths\s*=\s*\[([^\]]*)\]", src)
    proxy_done = False
    for m in re.finditer(r"\b(%s)\.(\w+)\s*\(" % "|".join(map(re.escape, sorted(names))), src):
        name = m.group(2)
        where = "%s:%d" % (rel, line_of(src, m.start()))
        parts = split_args(call_args(src, m.end() - 1))
        if name in METHODS:
            path = literal(parts[0]) if parts else None
            if path is None:
                unparsed.append("%s: %s.%s has no plain string path" % (where, m.group(1), name))
            else:
                found.append(("dashboard", name.upper(), join(prefix, path), where))
        elif name == "use":
            if len(parts) == 1 and IDENT.match(parts[0]):
                continue  # middleware such as requireMobileApiKey
            if parts and parts[0] == "basePath" and pp and not proxy_done:
                proxy_done = True
                for base in re.findall(r"""['"`]([^'"`]+)['"`]""", pp.group(1)):
                    found.append(("dashboard", "ANY", join(prefix, base + "/*"), where))
                continue
            unparsed.append("%s: %s.use(%s) is not a form the checker reads" % (
                where, m.group(1), ", ".join(parts)[:60]))
        else:
            unparsed.append("%s: %s.%s is not a form the checker reads" % (where, m.group(1), name))


def dashboard_routes(unparsed):
    found = []
    index_rel = DASHBOARD_INDEX
    index = blank_comments(read(index_rel))
    imports = {}
    for m in re.finditer(r"""import\s+(\w+)(?:\s*,\s*\{[^}]*\})?\s+from\s+['"]\./routes/(\w+)['"]""", index):
        imports[m.group(1)] = "dashboard/server/routes/%s.ts" % m.group(2)
    for m in re.finditer(r"\bapp\.(\w+)\s*\(", index):
        name = m.group(1)
        where = "%s:%d" % (index_rel, line_of(index, m.start()))
        parts = split_args(call_args(index, m.end() - 1))
        if name in METHODS:
            path = literal(parts[0]) if parts else None
            if path is None:
                unparsed.append("%s: app.%s has no plain string path" % (where, name))
            else:
                found.append(("dashboard", name.upper(), path, where))
        elif name == "use":
            prefix = literal(parts[0]) if parts else None
            rest = parts[1:] if prefix is not None else parts
            prefix = prefix or ""
            if any("express.static" in p for p in rest):
                found.append(("dashboard", "GET", join(prefix, "*") if prefix else "/<static file>", where))
            elif rest and IDENT.match(rest[-1]) and rest[-1] in imports:
                router_routes(imports[rest[-1]], prefix, found, unparsed)
            elif not prefix and len(rest) == 1 and MIDDLEWARE_CALLS.match(rest[0]):
                continue  # known middleware such as express.json()
            else:
                unparsed.append("%s: app.use(%s) mounts something that is not a router imported from ./routes" % (
                    where, ", ".join(parts)[:60]))
        elif name not in APP_IGNORED:
            unparsed.append("%s: app.%s is not a form the checker reads" % (where, name))
    return found


def go_files(top):
    for base, dirs, files in os.walk(os.path.join(root, top)):
        dirs[:] = sorted(d for d in dirs if not d.startswith(".") and d != "vendor")
        for name in sorted(files):
            if name.endswith(".go") and not name.endswith("_test.go"):
                yield os.path.relpath(os.path.join(base, name), root)


def agent_routes(unparsed):
    seen = {}
    for rel in go_files("agent"):
        src = blank_comments(read(rel), "go")
        for m in re.finditer(r"\b(\w+)\.(Handle|HandleFunc)\s*\(", src):
            where_line = line_of(src, m.start())
            parts = split_args(call_args(src, m.end() - 1))
            arg = parts[0] if parts else ""
            lm = re.fullmatch(r'"([^"\\]*)"|`([^`]*)`', arg)
            if not lm:
                unparsed.append("%s:%d: %s.%s has no plain string pattern" % (rel, where_line, m.group(1), m.group(2)))
                continue
            pattern = lm.group(1) if lm.group(1) is not None else lm.group(2)
            pm = re.fullmatch(r"([A-Z]+)\s+(\S+)", pattern)
            method, path = (pm.group(1), pm.group(2)) if pm else ("ANY", pattern)
            seen.setdefault((method, path, rel), []).append(str(where_line))
    return [("agent", method, path, "%s:%s" % (rel, ",".join(lines)))
            for (method, path, rel), lines in seen.items()]


def cli_calls():
    calls = []
    for rel in go_files("cli"):
        src = blank_comments(read(rel), "go")
        for m in re.finditer(r'Sprintf\(\s*"%s(/api/[^"?%]*)', src):
            calls.append((m.group(1), "%s:%d" % (rel, line_of(src, m.start()))))
    return calls


def web_calls():
    calls = []
    top = os.path.join(root, "dashboard", "src")
    for base, dirs, files in os.walk(top):
        dirs[:] = sorted(d for d in dirs if d != "node_modules" and not d.startswith("."))
        for name in sorted(files):
            if not name.endswith((".ts", ".tsx")) or ".test." in name or ".spec." in name:
                continue
            rel = os.path.relpath(os.path.join(base, name), root)
            if rel == "dashboard/src/utils/demo.ts":
                continue
            src = blank_comments(read(rel))
            for m in re.finditer(r"""['"`]((?:\$\{[^}]*\})?/api/[^'"`]*)['"`]""", src):
                path = re.sub(r"^\$\{[^}]*\}", "", m.group(1))
                path = path.split("?")[0]
                path = re.sub(r"\$\{[^}]*\}", ":param", path)
                path = re.sub(r"\$\{.*$", "", path, flags=re.S).rstrip("/")  # nested template literal
                calls.append((path, rel, "%s:%d" % (rel, line_of(src, m.start()))))
    return calls


def mobile_cases():
    src = blank_comments(read(MOBILE_TESTS))
    return [m.group(2) for m in re.finditer(r"""\bit\(\s*(['"`])((?:(?!\1).)+)\1""", src)]


def path_matches(entry_path, call_path):
    if entry_path == call_path:
        return True
    if entry_path.endswith("/*"):
        return call_path.startswith(entry_path[:-1])
    a, b = entry_path.split("/"), call_path.split("/")
    if len(a) != len(b):
        return False
    return all(x == y or (x.startswith(":") and y) for x, y in zip(a, b))


def as_list(value, what):
    if value is None:
        return []
    if not isinstance(value, list) or not all(isinstance(v, dict) for v in value):
        raise SetupError("%s must be a list of mappings" % what)
    return value


def main():
    unparsed = []
    dashboard_present = os.path.exists(os.path.join(root, DASHBOARD_INDEX))
    declared = (dashboard_routes(unparsed) if dashboard_present else []) + agent_routes(unparsed)
    if mode == "list":
        for service, method, path, where in declared:
            print("%-9s %-6s %-40s %s" % (service, method, path, where))
        for path, where in cli_calls():
            print("cli-call  %-6s %-40s %s" % ("GET", path, where))
        for path, _, where in web_calls():
            print("web-call  %-6s %-40s %s" % ("", path, where))
        for item in unparsed:
            print("unparsed  " + item)
        return 0

    if not os.path.exists(MAP):
        print("check-legacy-routes: %s does not exist." % os.path.relpath(MAP, root))
        print("check-legacy-routes: %d routes in the source have no entry:" % len(declared))
        for service, method, path, where in declared:
            print("  missing  %-9s %-6s %-40s %s" % (service, method, path, where))
        return 1

    try:
        with open(MAP, encoding="utf-8") as fh:
            doc = yaml.safe_load(fh)
    except yaml.YAMLError as err:
        raise SetupError("api/legacy-routes.yaml is not valid YAML: %s" % err)
    except OSError as err:
        raise SetupError("cannot read api/legacy-routes.yaml: %s" % (err.strerror or err))
    if doc is None:
        doc = {}
    if not isinstance(doc, dict):
        raise SetupError("api/legacy-routes.yaml must be a mapping at the top level")
    entries = as_list(doc.get("routes"), "routes")
    retired = doc.get("retired_sources") or {}
    if not isinstance(retired, dict) or not all(
            isinstance(v, dict) and isinstance(v.get("removed_by"), str) for v in retired.values()):
        raise SetupError("retired_sources must map a service to {removed_by: <packet>, ...}")
    tests = as_list(doc.get("tests"), "tests")
    skips_list = as_list(doc.get("not_calls"), "not_calls")
    issue_list = as_list(doc.get("issues"), "issues")
    for section, items in (("routes", entries), ("tests", tests), ("not_calls", skips_list), ("issues", issue_list)):
        for n, item in enumerate(items):
            for field in ID_FIELDS[section]:
                v = item.get(field)
                if v is not None and (isinstance(v, bool) or not isinstance(v, (str, int))):
                    raise SetupError("%s[%d].%s must be a single string or number" % (section, n, field))
    for n, e in enumerate(entries):
        for field in ("disposition", "auth", "source", "retire_reason", "decision", "keep_reason",
                      "manual_reason"):
            v = e.get(field)
            if v is not None and not isinstance(v, str):
                raise SetupError("routes[%d].%s must be a string" % (n, field))
        rep = e.get("replacement")
        if isinstance(rep, dict):
            for field in ("operation", "owner"):
                if rep.get(field) is not None and not isinstance(rep.get(field), str):
                    raise SetupError("routes[%d].replacement.%s must be a string" % (n, field))
        for field in ("consumers", "features"):
            v = e.get(field)
            if v is not None and not (isinstance(v, list) and all(isinstance(x, str) for x in v)):
                raise SetupError("routes[%d].%s must be a list of strings" % (n, field))

    def label(e):
        return e.get("id") or "<entry without id: %s %s %s>" % (e.get("service"), e.get("method"), e.get("path"))

    problems = ["unparsed route call: " + u for u in unparsed]
    unknown_retired = sorted(set(retired) - {"dashboard"})
    if unknown_retired:
        problems.append("retired_sources names a service whose source cannot be retired: %s" % ", ".join(unknown_retired))
    dashboard_retired = "dashboard" in retired
    if dashboard_present and dashboard_retired:
        problems.append("retired_sources names dashboard, but %s is back" % DASHBOARD_INDEX)
    if not dashboard_present and not dashboard_retired:
        problems.append("%s does not exist and retired_sources does not name dashboard" % DASHBOARD_INDEX)
    ids = set()
    for e in entries:
        rid = label(e)
        if e.get("id"):
            if rid in ids:
                problems.append("%s: id used twice" % rid)
            ids.add(rid)
        for key in REQUIRED:
            if e.get(key) in (None, "", []):
                problems.append("%s: missing %s" % (rid, key))
        tm = e.get("timeout_ms")
        if tm is not None and tm != "none" and not (type(tm) is int and tm > 0):
            problems.append("%s: timeout_ms must be a positive number of ms or none" % rid)
        responses = e.get("responses") or []
        if not isinstance(responses, list):
            problems.append("%s: responses must be a list" % rid)
            responses = []
        for r in responses:
            if not RESPONSE_START.match(str(r)):
                problems.append("%s: response %r must start with a status code or passthrough" % (rid, r))
        for c in e.get("consumers") or []:
            if c not in CONSUMERS:
                problems.append("%s: unknown consumer %r" % (rid, c))
        disp = e.get("disposition")
        if disp not in DISPOSITIONS:
            problems.append("%s: disposition must be one of %s" % (rid, sorted(DISPOSITIONS)))
        elif disp == "replace":
            rep = e.get("replacement")
            if not isinstance(rep, dict) or not rep.get("operation") or not rep.get("owner"):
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
    for k, group in by_key.items():
        if len(group) > 1:
            problems.append("%s: these entries share one route (%s)" % (
                ", ".join(label(e) for e in group), " ".join(map(str, k))))

    matched = set()
    for service, method, path, where in declared:
        hits = by_key.get(key(service, method, path), [])
        if not hits:
            problems.append("missing entry: %s %s %s (%s)" % (service, method, path, where))
        for e in hits:
            matched.add(id(e))
    for e in entries:
        if id(e) in matched or (e.get("match") == "manual" and e.get("manual_reason")):
            continue
        if e.get("service") in retired:
            continue  # checked as written; its source is gone
        problems.append("%s: %s %s %s is not declared in the source" % (
            label(e), e.get("service"), e.get("method"), e.get("path")))

    def resolves(path, consumers_wanted):
        for e in entries:
            if path_matches(str(e.get("path") or ""), path) and set(e.get("consumers") or []) & consumers_wanted:
                return True
        return False

    cli = cli_calls()
    for path, where in cli:
        if not resolves(path, {"cli"}):
            problems.append("cli call %s (%s) has no entry listing consumer cli" % (path, where))

    web = web_calls()
    skips = {(item.get("file"), item.get("literal")) for item in skips_list}
    seen_web = {(rel, path) for path, rel, _ in web}
    for file_, lit in sorted(skips, key=str):
        count = sum(1 for path, rel, _ in web if (rel, path) == (file_, lit))
        if count > 1:
            problems.append("not_calls item %s in %s skips %d calls; list it only if every one is not a call" % (
                lit, file_, count))
    for file_, lit in sorted(skips - seen_web, key=str):
        problems.append("not_calls item %s in %s no longer appears in the web client" % (lit, file_))
    for path, rel, where in web:
        if (rel, path) in skips:
            continue
        if not resolves(path, {"web", "web-direct"}):
            problems.append("web literal %s (%s) has no entry listing consumer web or web-direct" % (path, where))

    mapped = {t.get("case"): t for t in tests}
    if dashboard_retired:
        # The mobile test file went with the server; every recorded case
        # keeps the v4 test it maps to.
        cases = list(mapped)
        for case, t in mapped.items():
            if not t.get("maps_to"):
                problems.append("tests item %r maps to no v4 test" % case)
    else:
        cases = mobile_cases() if dashboard_present else []
        for case in cases:
            t = mapped.get(case)
            if not t or not t.get("maps_to"):
                problems.append("mobile test %r is not mapped to a planned v4 test" % case)
        for case in mapped:
            if case not in cases:
                problems.append("tests item %r matches no case in %s" % (case, MOBILE_TESTS))

    streams = doc.get("streams")
    if not isinstance(streams, dict) or not streams.get("comparison"):
        problems.append("streams.comparison is missing")
    issues = {i.get("issue"): i for i in issue_list}
    for number in (144, 153):
        if not (issues.get(number) or {}).get("disposition"):
            problems.append("issue #%d has no disposition" % number)

    if problems:
        print("check-legacy-routes: %d problems" % len(problems))
        for p in problems:
            print("  " + p)
        return 1

    counts = {}
    for e in entries:
        counts[e["disposition"]] = counts.get(e["disposition"], 0) + 1
    print("check-legacy-routes: ok, %d source routes, %d entries (replace %d, retire %d, keep %d), "
          "%d cli calls, %d web literals, %d mobile test cases mapped" % (
              len(declared), len(entries), counts.get("replace", 0), counts.get("retire", 0),
              counts.get("keep", 0), len(cli), len(web), len(cases)))
    return 0


try:
    sys.exit(main())
except SetupError as err:
    print("check-legacy-routes: %s" % err, file=sys.stderr)
    sys.exit(2)
PY
