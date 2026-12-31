#!/usr/bin/env python3
"""Turn one raw HTTP capture into a stable JSON document.

Usage: normalize.py <name> <status> <headers-file> <body-file> [--volatile-numbers]

Keys are sorted; timestamps, generated IDs, durations and secrets become
placeholders, so two runs over the same fixtures give the same file.
--volatile-numbers also replaces every number (used for host resource
readings, which depend on the machine).
"""
import json
import os
import re
import sys

KEEP_HEADERS = ("content-type", "cache-control", "www-authenticate", "x-content-type-options",
                "access-control-allow-origin", "retry-after", "location")
ISO = re.compile(r"\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?")
LOCALE_TIME = re.compile(r"\d{1,2}/\d{1,2}/\d{4},? \d{1,2}:\d{2}(?::\d{2})?(?: ?[AP]M)?")
CLF_TIME = re.compile(r"\d{2}/[A-Z][a-z]{2}/\d{4}:\d{2}:\d{2}:\d{2} [+-]\d{4}")
UUID = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")
TIME_KEY = re.compile(r"(^|_)(time|timestamp|date|at|uptime|until|since|last_(checked|seen|success|error))$|"
                      r"^(generated|started|checked)_?at$", re.I)
CAMEL_TIME_KEY = re.compile(r"[a-z0-9](At|Time|UTC)$|^last[A-Z][a-z]+$")
ID_KEY = re.compile(r"(^|_)id$|Id$|^ids$|_ids$", re.I)
SECRET_KEY = re.compile(r"token|api_?key|secret|password|authorization", re.I)
DURATION_KEY = re.compile(r"(latency|elapsed|response_time_ms|responseTimeMs)$", re.I)
HOST_KEY = re.compile(r"^(model|hostname|kernel|platform_?version)$", re.I)
# Directories of the machine that made the capture (checkout, temp data), given
# by run-stack.sh, are replaced wherever they appear.
LOCAL_DIRS = [d for d in os.environ.get("BASELINE_SCRUB_PATHS", "").split(":") if len(d) > 1]
BASELINE_DIR = re.compile(r"(?:/[^\s\"'/]+)*/tests/baseline/")


def scrub_string(value: str) -> str:
    value = ISO.sub("<time>", value)
    value = CLF_TIME.sub("<time>", value)
    value = LOCALE_TIME.sub("<time>", value)
    value = BASELINE_DIR.sub("<baseline>/", value)
    for local in LOCAL_DIRS:
        value = value.replace(local, "<local>")
    return UUID.sub("<uuid>", value)


def is_time_key(key: str) -> bool:
    return bool(TIME_KEY.search(key) or CAMEL_TIME_KEY.search(key))


def scrub(value, key="", volatile=False):
    if SECRET_KEY.search(key) and isinstance(value, (dict, list)) and value:
        return "<redacted>"
    if isinstance(value, dict):
        return {k: scrub(v, k, volatile) for k, v in sorted(value.items())}
    if isinstance(value, list):
        return [scrub(v, key, volatile) for v in value]
    if SECRET_KEY.search(key) and value not in ("", None, False, True):
        return "<redacted>"
    if isinstance(value, str):
        if HOST_KEY.search(key) and value:
            return "<host>"
        if is_time_key(key) and value:
            return "<time>"
        if ID_KEY.search(key) and UUID.search(value):
            return "<uuid>"
        return scrub_string(value)
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        if is_time_key(key):
            return "<time>"
        if volatile or DURATION_KEY.search(key):
            return "<number>"
    return value


def main() -> None:
    name, status, headers_file, body_file = sys.argv[1:5]
    volatile = "--volatile-numbers" in sys.argv[5:]
    headers = {}
    with open(headers_file, encoding="utf-8", errors="replace") as fh:
        for line in fh:
            if ":" in line:
                k, v = line.split(":", 1)
                if k.strip().lower() in KEEP_HEADERS:
                    headers[k.strip().lower()] = scrub_string(v.strip())
    with open(body_file, encoding="utf-8", errors="replace") as fh:
        raw = fh.read()
    try:
        body = scrub(json.loads(raw), volatile=volatile)
    except ValueError:
        # Blank lines are dropped and repeats collapsed, so a stream cut after a
        # fixed time keeps the same shape however many keep-alives it caught.
        lines = []
        for line in (scrub_string(line) for line in raw.splitlines()):
            if line.strip() and (not lines or lines[-1] != line):
                lines.append(line)
        body = {"text": [line if len(line) <= 2000 else line[:2000] + "...<cut>" for line in lines[:200]]}
        if volatile:
            body["text"] = [re.sub(r"\d+(\.\d+)?", "<n>", line) for line in body["text"]]
    out = {"capture": name, "status": int(status), "headers": headers, "body": body}
    json.dump(out, sys.stdout, indent=2, sort_keys=True, ensure_ascii=False)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
