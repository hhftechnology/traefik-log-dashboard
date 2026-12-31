#!/usr/bin/env python3
"""Generate the synthetic Traefik logs used by the v3 baseline captures.

Every value is made up. Client addresses come from the documentation ranges
(192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24 and 2001:db8::/32), hosts use
example.com and example.net, and the clock is fixed, so the same seed always
writes byte-identical files. Run from anywhere:

    python3 tests/baseline/fixtures/gen.py
"""
import json
import random
from datetime import datetime, timedelta, timezone
from pathlib import Path

SEED = 20260115
START = datetime(2026, 1, 15, 12, 0, 0, tzinfo=timezone.utc)
STEP = timedelta(seconds=5)
JSON_LINES = 600
CLF_LINES = 200
ERROR_LINES = 30

SERVICES = [f"svc-{name}@docker" for name in (
    "web", "api", "auth", "billing", "search", "media", "cdn", "admin", "docs",
    "status", "mail", "chat", "shop", "blog", "metrics", "queue", "files")]
HOSTS = ["app.example.com", "api.example.com", "www.example.net", "admin.example.net"]
PATHS = ["/", "/login", "/api/v1/items", "/api/v1/items/42", "/static/app.js",
         "/static/site.css", "/images/logo.png", "/search?q=test", "/health",
         "/checkout", "/old-page", "/docs/getting-started"]
METHODS = ["GET"] * 8 + ["POST", "POST", "PUT", "DELETE", "HEAD"]
# Status 0 is what Traefik logs when the client goes away before a response.
STATUSES = [200] * 12 + [201, 204, 301, 302, 304, 400, 401, 403, 404, 404, 429, 499, 500, 502, 503, 504, 0]
AGENTS = [
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_2) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Safari/605.1.15",
    "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
    "Mozilla/5.0 (iPhone; CPU iPhone OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148",
    "curl/8.5.0",
    "baseline-probe/1.0",
]


def client_addresses(rng: random.Random) -> list[str]:
    v4 = [f"{net}.{rng.randint(1, 254)}" for net in ("192.0.2", "198.51.100", "203.0.113") for _ in range(6)]
    v6 = [f"2001:db8:{rng.randint(1, 0xffff):x}::{rng.randint(1, 0xffff):x}" for _ in range(6)]
    return v4 + v6


def access_records(rng: random.Random, count: int) -> list[dict]:
    clients = client_addresses(rng)
    records = []
    for i in range(count):
        seq = i + 1
        status = rng.choice(STATUSES)
        service = SERVICES[i % len(SERVICES)] if i < len(SERVICES) else rng.choice(SERVICES)
        duration_ms = rng.choice([2, 5, 12, 25, 40, 80, 150, 300, 750, 1500, 4200])
        records.append({
            "seq": seq,
            "time": START + STEP * i,
            "client": rng.choice(clients),
            "host": rng.choice(HOSTS),
            "method": rng.choice(METHODS),
            "path": rng.choice(PATHS),
            "status": status,
            "size": 0 if status in (0, 204, 304) else rng.randint(120, 48000),
            "duration_ms": duration_ms,
            "service": service,
            "router": service.replace("svc-", "rt-"),
            "agent": rng.choice(AGENTS),
            "referer": rng.choice(["-", "https://www.example.net/", "https://app.example.com/home"]),
            "redirected": status in (301, 302),
        })
    return records


def to_json_line(r: dict) -> str:
    ns = r["duration_ms"] * 1_000_000
    backend = f"http://10.0.{SERVICES.index(r['service']) + 1}.10:8080"
    line = {
        "ClientAddr": f"[{r['client']}]:51000" if ":" in r["client"] else f"{r['client']}:51000",
        "ClientHost": r["client"],
        "ClientPort": "51000",
        "ClientUsername": "-",
        "DownstreamContentSize": r["size"],
        "DownstreamStatus": r["status"],
        "Duration": ns,
        "OriginContentSize": r["size"],
        "OriginDuration": ns - 100_000 if ns > 100_000 else ns,
        "OriginStatus": r["status"],
        "Overhead": 100_000,
        "RequestAddr": r["host"],
        "RequestContentSize": 0,
        "RequestCount": r["seq"],
        "RequestHost": r["host"],
        "RequestMethod": r["method"],
        "RequestPath": r["path"],
        "RequestPort": "-",
        "RequestProtocol": "HTTP/2.0",
        "RequestScheme": "https",
        "RetryAttempts": 1 if r["status"] in (502, 503) else 0,
        "RouterName": r["router"],
        "ServiceAddr": backend.removeprefix("http://"),
        "ServiceName": r["service"],
        "ServiceURL": backend,
        "StartLocal": r["time"].isoformat().replace("+00:00", "Z"),
        "StartUTC": r["time"].isoformat().replace("+00:00", "Z"),
        "entryPointName": "websecure",
        "level": "info",
        "msg": "",
        "request_User-Agent": r["agent"],
        "request_Referer": "" if r["referer"] == "-" else r["referer"],
        "request_X-Request-Id": f"req-{r['seq']:06d}",
        "time": r["time"].isoformat().replace("+00:00", "Z"),
    }
    if r["redirected"]:
        line["downstream_Location"] = f"https://{r['host']}/new-page"
    return json.dumps(line, sort_keys=True)


def to_clf_line(r: dict) -> str:
    stamp = r["time"].strftime("%d/%b/%Y:%H:%M:%S +0000")
    size = "-" if r["size"] == 0 else str(r["size"])
    backend = f"http://10.0.{SERVICES.index(r['service']) + 1}.10:8080"
    return (f'{r["client"]} - - [{stamp}] "{r["method"]} {r["path"]} HTTP/1.1" {r["status"]} {size} '
            f'"{r["referer"]}" "{r["agent"]}" {r["seq"]} "{r["router"]}" "{backend}" {r["duration_ms"]}ms')


def error_lines(rng: random.Random, count: int) -> list[str]:
    messages = [
        ("error", "service svc-api@docker: dial tcp 10.0.2.10:8080: connect: connection refused"),
        ("warn", "router rt-old-page@docker uses a deprecated rule syntax"),
        ("error", "unable to obtain ACME certificate for domain www.example.net"),
        ("info", "configuration loaded from provider docker"),
        ("warn", "health check failed for svc-media@docker: 503"),
    ]
    out = []
    for i in range(count):
        level, msg = messages[i % len(messages)]
        when = START + timedelta(seconds=97 * i)
        out.append(json.dumps({"level": level, "msg": msg, "time": when.isoformat().replace("+00:00", "Z")}, sort_keys=True))
    return out


def main() -> None:
    here = Path(__file__).resolve().parent
    rng = random.Random(SEED)
    json_records = access_records(rng, JSON_LINES)
    clf_records = access_records(rng, CLF_LINES)
    (here / "01-access.json.log").write_text("\n".join(to_json_line(r) for r in json_records) + "\n")
    (here / "02-access.clf.log").write_text("\n".join(to_clf_line(r) for r in clf_records) + "\n")
    (here / "03-traefik.log").write_text("\n".join(error_lines(rng, ERROR_LINES)) + "\n")
    (here / "00-empty.log").write_text("")


if __name__ == "__main__":
    main()
