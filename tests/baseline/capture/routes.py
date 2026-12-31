"""Compare routes.tsv with the routes the v3 source declares.

    python3 -I tests/baseline/capture/routes.py <repo root>

Prints each route found in only one of the two and exits with their count
(capped at 255). Reads agent/cmd/agent/main.go and dashboard/server.
"""
import re
import sys
from pathlib import Path

here = Path(__file__).resolve().parent
repo = Path(sys.argv[1]).resolve()


def listed():
    rows = set()
    for line in (here / "routes.tsv").read_text().splitlines():
        if not line or line.startswith("#"):
            continue
        service, method, path = line.split("\t")[:3]
        rows.add((service, method, path))
    return rows


def declared():
    rows = set()
    main_go = (repo / "agent/cmd/agent/main.go").read_text()
    for path in re.findall(r'HandleFunc\("([^"]+)"', main_go):
        rows.add(("agent", "ANY", path))

    server = repo / "dashboard/server"
    index = (server / "index.ts").read_text()
    # import fooRoutes from './routes/foo'  ->  foo.ts mounted where app.use names it
    imports = dict(re.findall(r"import (\w+)(?:, \{[^}]*\})? from '\./routes/(\w+)'", index))
    mounts = {}
    for prefix, rest in re.findall(r"app\.use\('([^']+)',\s*([^)]*)\)", index):
        name = rest.split(",")[-1].strip()
        if name in imports:
            mounts.setdefault(imports[name], []).append(prefix)
    for method, path in re.findall(r"app\.(get|post|patch|put|delete)\('([^']+)'", index):
        rows.add(("dashboard", method.upper(), path))
    if re.search(r"app\.use\('/assets',\s*express\.static", index):
        rows.add(("dashboard", "GET", "/assets/*"))
    for route_file, prefixes in mounts.items():
        text = (server / "routes" / f"{route_file}.ts").read_text()
        for method, path in re.findall(r"router\.(get|post|patch|put|delete)\('([^']+)'", text):
            for prefix in prefixes:
                rows.add(("dashboard", method.upper(), prefix + ("" if path == "/" else path)))
    proxy = (server / "routes/proxy.ts").read_text()
    match = re.search(r"const proxyPaths = \[([^\]]*)\]", proxy)
    for base in re.findall(r"'([^']+)'", match.group(1) if match else ""):
        rows.add(("dashboard", "ANY", base + "/*"))
    return rows


have, want = listed(), declared()
problems = [f"in source, not in routes.tsv: {' '.join(r)}" for r in sorted(want - have)]
problems += [f"in routes.tsv, not in source: {' '.join(r)}" for r in sorted(have - want)]
for p in problems:
    print(p)
sys.exit(min(len(problems), 255))
