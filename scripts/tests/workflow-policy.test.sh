#!/usr/bin/env bash
# Checks that no GitHub Actions workflow a pull request can start gets
# credentials or publishes anything. A workflow fails when it uses the
# pull_request_target trigger at all, or, when it runs on pull_request:
#   - it references secrets (secrets.<name> or "secrets: inherit"),
#   - it logs in to a registry with docker/login-action,
#   - a step sets push: to true or to an expression,
#   - it has no top-level permissions block, or that block grants write
#     access (write-all, or any scope set to write),
#   - a step or reusable workflow is not pinned to a full 40-character commit
#     SHA (local ./ paths and docker:// images pinned by digest are allowed),
#   - an actions/checkout step does not set persist-credentials: false.
# A workflow whose pull_request trigger lists only the closed type runs on
# the merged commit, not on the pull request's code; it is still checked,
# since it is started by a pull request.
#
# Usage:
#   bash scripts/tests/workflow-policy.test.sh [workflow file...]
#       checks the files given, or every .github/workflows/*.yml and *.yaml
#   bash scripts/tests/workflow-policy.test.sh --self-test
#       runs each rule against a small workflow that breaks only that rule
#       and checks that the rule, and only that rule, fails it
#
# Needs python3 with PyYAML (set PYTHON to use another interpreter). Exits 1
# and lists every finding when a check fails, 2 on a usage or setup error.

set -euo pipefail

python="${PYTHON:-python3}"
if ! "$python" -I -c 'import yaml' > /dev/null 2>&1; then
  echo "workflow policy: needs $python with PyYAML" >&2
  exit 2
fi

root="$(git rev-parse --show-toplevel)"
cd "$root"

if [ "${1:-}" != "--self-test" ]; then
  if [ "$#" -eq 0 ]; then
    shopt -s nullglob
    set -- .github/workflows/*.yml .github/workflows/*.yaml
    shopt -u nullglob
  fi
  if [ "$#" -eq 0 ]; then
    echo "workflow policy: no workflow files found" >&2
    exit 2
  fi
fi

exec "$python" -I - "$@" <<'PY'
import re
import sys

import yaml

SHA = re.compile(r"^[0-9a-f]{40}$")
DIGEST = re.compile(r"@sha256:[0-9a-f]{64}$")
SECRET_REF = re.compile(r"\bsecrets\s*\.")


class Loader(yaml.SafeLoader):
    """Keeps 'on' as a string key (YAML 1.1 reads a bare on as true)."""


Loader.yaml_implicit_resolvers = {
    first: [(tag, regexp) for tag, regexp in resolvers if tag != "tag:yaml.org,2002:bool"]
    for first, resolvers in yaml.SafeLoader.yaml_implicit_resolvers.items()
}


def is_true(value):
    return value is True or (isinstance(value, str) and value.strip().lower() == "true")


def is_false(value):
    return value is False or (isinstance(value, str) and value.strip().lower() == "false")


def triggers(doc):
    on = doc.get("on", {})
    if isinstance(on, str):
        return {on: None}
    if isinstance(on, list):
        return {name: None for name in on}
    if isinstance(on, dict):
        return on
    return {}


def walk(node, path=""):
    """Yields (path, key, value) for every mapping entry, depth first."""
    if isinstance(node, dict):
        for key, value in node.items():
            here = f"{path}.{key}" if path else str(key)
            yield here, key, value
            yield from walk(value, here)
    elif isinstance(node, list):
        for index, value in enumerate(node):
            yield from walk(value, f"{path}[{index}]")


def strings(node):
    if isinstance(node, str):
        yield node
    elif isinstance(node, dict):
        for key, value in node.items():
            yield from strings(key)
            yield from strings(value)
    elif isinstance(node, list):
        for value in node:
            yield from strings(value)


def grants_write(permissions):
    if isinstance(permissions, str):
        return permissions.strip() == "write-all"
    if isinstance(permissions, dict):
        return any(str(value).strip() == "write" for value in permissions.values())
    return False


def pinned(uses):
    if uses.startswith("./"):
        return True
    if uses.startswith("docker://"):
        return bool(DIGEST.search(uses))
    ref = uses.rpartition("@")[2] if "@" in uses else ""
    return bool(SHA.match(ref))


def action(uses):
    return uses.split("@", 1)[0].lower() if isinstance(uses, str) else ""


def check(text):
    """Returns (runs_on_pull_request, findings) for one workflow's text."""
    doc = yaml.load(text, Loader=Loader) or {}
    if not isinstance(doc, dict):
        return False, ["is not a workflow (the top level is not a mapping)"]
    on = triggers(doc)
    findings = []
    if "pull_request_target" in on:
        findings.append("uses the pull_request_target trigger")
    if "pull_request" not in on and "pull_request_target" not in on:
        return False, findings

    for value in strings(doc):
        if SECRET_REF.search(value):
            findings.append(f"references a secret: {value.strip()[:80]}")
    for path, key, value in walk(doc):
        if key == "secrets" and value == "inherit":
            findings.append(f"passes every secret on ({path})")
        if key == "uses" and isinstance(value, str):
            if action(value) == "docker/login-action":
                findings.append(f"logs in to a registry ({path})")
            if not pinned(value):
                findings.append(f"is not pinned to a commit SHA: {value} ({path})")
        if key == "push" and path.endswith(".with.push"):
            if is_true(value) or (isinstance(value, str) and "${{" in value):
                findings.append(f"pushes an image: push: {value} ({path})")

    if "permissions" not in doc:
        findings.append("has no top-level permissions block")
    elif grants_write(doc["permissions"]):
        findings.append(f"grants write access at the top level: {doc['permissions']}")

    for job_id, job in (doc.get("jobs") or {}).items():
        for index, step in enumerate((job or {}).get("steps") or []):
            if action((step or {}).get("uses")) == "actions/checkout":
                persist = (step.get("with") or {}).get("persist-credentials")
                if not is_false(persist):
                    findings.append(
                        f"checks out without persist-credentials: false (jobs.{job_id}.steps[{index}])"
                    )
    return True, list(dict.fromkeys(findings))


def run(paths):
    failed = 0
    for path in paths:
        try:
            with open(path, encoding="utf-8") as handle:
                on_pr, findings = check(handle.read())
        except (OSError, yaml.YAMLError) as error:
            print(f"FAIL {path}: cannot be read: {error}")
            failed += 1
            continue
        if findings:
            failed += 1
            for finding in findings:
                print(f"FAIL {path}: {finding}")
        elif on_pr:
            print(f"ok   {path}: runs on pull requests without credentials or publishing")
        else:
            print(f"ok   {path}: does not run on pull requests")
    print(f"{len(paths) - failed} passed, {failed} failed")
    return 1 if failed else 0


GOOD = """\
on:
  pull_request:
    branches: [main]
permissions:
  contents: read
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - uses: docker/build-push-action@c3c9e263c25d99ce0380d002d59b67737d91b0dc # v7.4.0
        with:
          push: false
      - run: echo ok
"""

BAD = {
    "pull_request_target": GOOD.replace("  pull_request:", "  pull_request_target:"),
    "secret reference": GOOD.replace("echo ok", "echo ${{ secrets.TOKEN }}"),
    "secrets inherit": GOOD.replace(
        "jobs:\n", "jobs:\n  call:\n    uses: ./.github/workflows/x.yml\n    secrets: inherit\n"
    ),
    "registry login": GOOD.replace(
        "      - run: echo ok",
        "      - uses: docker/login-action@8aa5831fb8d48d8f76594c7ddde61ae58019f550 # v4.8.0\n"
        "      - run: echo ok",
    ),
    "push true": GOOD.replace("push: false", "push: true"),
    "push expression": GOOD.replace("push: false", "push: ${{ github.event_name != 'pull_request' }}"),
    "no permissions": GOOD.replace("permissions:\n  contents: read\n", ""),
    "write permission": GOOD.replace("contents: read", "contents: write"),
    "write-all": GOOD.replace("permissions:\n  contents: read", "permissions: write-all"),
    "tag instead of a SHA": GOOD.replace(
        "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1", "actions/checkout@v7"
    ),
    "short SHA": GOOD.replace(
        "docker/build-push-action@c3c9e263c25d99ce0380d002d59b67737d91b0dc", "docker/build-push-action@c3c9e26"
    ),
    "unpinned docker image": GOOD.replace("      - run: echo ok", "      - uses: docker://alpine:3.25"),
    "persisted credentials": GOOD.replace("persist-credentials: false", "persist-credentials: true"),
    "checkout without with": GOOD.replace("        with:\n          persist-credentials: false\n", ""),
}


def self_test():
    failed = 0
    on_pr, findings = check(GOOD)
    if on_pr and not findings:
        print("ok   good workflow passes")
    else:
        print(f"FAIL good workflow: {findings}")
        failed += 1
    on_pr, findings = check(GOOD.replace("  pull_request:", "  push:"))
    if not on_pr and not findings:
        print("ok   push-only workflow is not checked")
    else:
        print(f"FAIL push-only workflow: {findings}")
        failed += 1
    for name, text in BAD.items():
        if text == GOOD:
            print(f"FAIL {name}: the fixture did not change the good workflow")
            failed += 1
            continue
        _, findings = check(text)
        if len(findings) == 1:
            print(f"ok   {name}: {findings[0]}")
        else:
            print(f"FAIL {name}: expected one finding, got {findings}")
            failed += 1
    total = len(BAD) + 2
    print(f"{total - failed} passed, {failed} failed")
    return 1 if failed else 0


args = sys.argv[1:]
sys.exit(self_test() if args == ["--self-test"] else run(args))
PY
