#!/usr/bin/env python3
"""Append synthetic, numbered Traefik JSON access lines to files at a fixed rate.

Used by collect.sh for the runtime run. The lines have the same format and
made-up values as tests/baseline/fixtures/gen.py (documentation IP ranges,
example.com hosts); only the sequence number and the time change, so every
line is new to the agent. Runs until it is stopped.

    append-logs.py --rate 50 FILE [FILE ...]
"""
import argparse
import random
import sys
import time
from datetime import datetime, timezone
from pathlib import Path

sys.dont_write_bytecode = True  # keep fixtures/ free of __pycache__
sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "fixtures"))
import gen  # noqa: E402

TICK = 0.1  # seconds between writes


def main() -> None:
    p = argparse.ArgumentParser()
    p.add_argument("--rate", type=float, default=50, help="lines per second per file")
    p.add_argument("--seed", type=int, default=gen.SEED)
    p.add_argument("files", nargs="+")
    a = p.parse_args()

    pool = gen.access_records(random.Random(a.seed), 1000)
    handles = [open(f, "a", buffering=1) for f in a.files]
    seq = 0
    start = time.monotonic()
    written = 0
    while True:
        due = int((time.monotonic() - start) * a.rate)
        now = datetime.now(timezone.utc).replace(microsecond=0)
        while written < due:
            seq += 1
            written += 1
            record = dict(pool[(seq - 1) % len(pool)], seq=seq, time=now)
            line = gen.to_json_line(record) + "\n"
            for h in handles:
                h.write(line)
        time.sleep(TICK)


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        pass
