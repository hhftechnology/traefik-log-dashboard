#!/usr/bin/env bash
# Checks that no GitHub Actions workflow a pull request can start gets
# credentials or publishes anything. A workflow fails when it uses the
# pull_request_target trigger at all, or, when it runs on pull_request or
# workflow_run (which a pull request's own workflows can set off):
#   - it references secrets in any form (secrets.<name>, secrets['<name>'],
#     toJSON(secrets) or "secrets: inherit"),
#   - it references the workflow's GitHub token (github.token),
#   - it logs in to a registry with docker/login-action,
#   - a step sets push: to true or to an expression,
#   - it has no top-level permissions block, or that block or any job's
#     permissions grant write access (write-all, or any scope set to write),
#   - a step or reusable workflow is not pinned to a full 40-character commit
#     SHA (local ./ paths and docker:// images pinned by digest are allowed),
#   - an actions/checkout step does not set persist-credentials: false.
# A reusable workflow (on: workflow_call) that a pull request workflow calls
# through a local uses: ./.github/workflows/<file>, directly or through
# another called workflow, is checked by the same rules, since it runs with
# the caller's event; declaring secrets under workflow_call is allowed, but
# reading one is not.
# A workflow whose pull_request trigger lists only the closed type runs on
# the merged commit, not on the pull request's code; it is still checked,
# since it is started by a pull request.
#
# The dev candidate jobs of main.yml (PUSH_ONLY below) may read secrets, log
# in, push and ask for write access, but only while their if: runs them on a
# push to dev-dashboard alone: a condition that names a pull request, or
# lacks the push or the branch, gets every finding back. The checkout rule
# still applies to them.
#
# The release job of main.yml (MAIN_ONLY below) may ask for write access and
# call the release workflow, passing on the two Docker Hub secrets by name
# (PASSED_ON below), but only while its if: runs it on a push to main alone. The workflow it calls is then not one that a pull request calls, so
# it is not checked by these rules; scripts/ci/workflow-policy.mjs still
# checks it.
#
# Paths given are read relative to the repository root.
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
import os
import re
import sys
import tempfile

import yaml

SHA = re.compile(r"^[0-9a-f]{40}$")
DIGEST = re.compile(r"@sha256:[0-9a-f]{64}$")
EXPRESSION = re.compile(r"\$\{\{(.*?)\}\}", re.S)
SECRET_REF = re.compile(r"\bsecrets\b")
TOKEN_REF = re.compile(r"\bgithub\s*(?:\.\s*token\b|\[\s*['\"]token['\"])", re.I)
# A SHA in a uses: line is written in lower case, as GitHub shows it.

# Jobs that build and publish the dev candidate, keyed on (workflow file
# name, job id). Exempt only when their if: needs a push to dev-dashboard.
PUSH_ONLY = {
    ("main.yml", "candidate"): "builds and pushes the dev candidate images",
    ("main.yml", "cli-dist"): "builds and attests the CLI binaries",
    ("main.yml", "publish-dev"): "moves the dev-dashboard tags",
}
PUSH_EVENT = re.compile(r"github\.event_name\s*==\s*'push'")
DEV_REF = re.compile(r"github\.ref\s*==\s*'refs/heads/dev-dashboard'")

# Jobs that release a merge into main, keyed on (workflow file name, job id).
# Exempt only when their if: needs a push to main.
MAIN_ONLY = {
    ("main.yml", "release"): "calls the release workflow",
}
# The only secrets that job may hand to the workflow it calls.
PASSED_ON = {name: "${{ secrets.%s }}" % name for name in ("DOCKERHUB_USERNAME", "DOCKERHUB_TOKEN")}
MAIN_REF = re.compile(r"github\.ref\s*==\s*'refs/heads/main'")


def condition_of(job):
    return str(job.get("if", "")) if isinstance(job, dict) else ""


def push_only(name, job_id, job):
    condition = condition_of(job)
    return (
        (name, job_id) in PUSH_ONLY
        and bool(PUSH_EVENT.search(condition))
        and bool(DEV_REF.search(condition))
        and "pull_request" not in condition
    )


def main_only(name, job_id, job):
    condition = condition_of(job)
    return (
        (name, job_id) in MAIN_ONLY
        and bool(PUSH_EVENT.search(condition))
        and bool(MAIN_REF.search(condition))
        and "pull_request" not in condition
    )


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


def references(node, where, findings):
    for value in strings(node):
        for expression in EXPRESSION.findall(value):
            if SECRET_REF.search(expression):
                findings.append(f"references a secret{where}: {value.strip()[:80]}")
            if TOKEN_REF.search(expression):
                findings.append(f"references the GitHub token{where}: {value.strip()[:80]}")


PR_TRIGGERS = {"pull_request", "pull_request_target", "workflow_run"}


def local_calls(doc, name=""):
    """Yields the repository paths of the local workflows a workflow calls,
    leaving out the calls of a release job that runs on a push to main only."""
    jobs = doc.get("jobs") if isinstance(doc, dict) else None
    for job_id, job in (jobs or {}).items() if isinstance(jobs, dict) else ():
        uses = job.get("uses") if isinstance(job, dict) else None
        if isinstance(uses, str) and uses.startswith("./") and not main_only(name, job_id, job):
            yield os.path.normpath(uses[2:].split("@", 1)[0])


def pr_called(root="."):
    """Returns the workflow paths that a pull request workflow calls, at any depth."""
    directory = os.path.join(root, ".github", "workflows")
    docs = {}
    names = sorted(os.listdir(directory)) if os.path.isdir(directory) else []
    for name in names:
        if not name.endswith((".yml", ".yaml")):
            continue
        path = os.path.normpath(os.path.join(".github", "workflows", name))
        try:
            with open(os.path.join(root, path), encoding="utf-8") as handle:
                docs[path] = yaml.load(handle.read(), Loader=Loader) or {}
        except (OSError, yaml.YAMLError):
            continue
    frontier = [path for path, doc in docs.items() if isinstance(doc, dict) and PR_TRIGGERS & set(triggers(doc))]
    called = set()
    while frontier:
        path = frontier.pop()
        for target in local_calls(docs.get(path), os.path.basename(path)):
            if target not in called:
                called.add(target)
                frontier.append(target)
    return called


def check(text, name="workflow.yml", called=False):
    """Returns (runs_on_pull_request, findings, exempt jobs) for one workflow.

    called is true for a reusable workflow that a pull request workflow calls.
    """
    doc = yaml.load(text, Loader=Loader) or {}
    if not isinstance(doc, dict):
        return False, ["is not a workflow (the top level is not a mapping)"], []
    on = triggers(doc)
    findings = []
    if "pull_request_target" in on:
        findings.append("uses the pull_request_target trigger")
    if not called and not PR_TRIGGERS & set(on):
        return False, findings, []

    jobs = doc.get("jobs") or {}
    references({k: v for k, v in doc.items() if k != "jobs"}, "", findings)
    exempt = []
    publishing = {job_id for job_id, job in jobs.items() if push_only(name, job_id, job)}
    for job_id in sorted(publishing):
        exempt.append(f"jobs.{job_id} {PUSH_ONLY[(name, job_id)]} on a dev-dashboard push only")
    releasing = {job_id for job_id, job in jobs.items() if main_only(name, job_id, job)}
    for job_id in sorted(releasing):
        exempt.append(f"jobs.{job_id} {MAIN_ONLY[(name, job_id)]} on a main push only")
    for job_id, job in jobs.items():
        if job_id in publishing:
            continue
        job_findings = []
        if job_id in releasing and isinstance(job.get("secrets"), dict):
            kept = {k: v for k, v in job["secrets"].items() if PASSED_ON.get(k) != v}
            job = {**job, "secrets": kept}
        references(job, f" (jobs.{job_id})", job_findings)
        if isinstance(job, dict) and grants_write(job.get("permissions")) and job_id not in releasing:
            job_findings.append(f"grants write access (jobs.{job_id}): {job['permissions']}")
        findings.extend(job_findings)
    checked = {**doc, "jobs": {k: v for k, v in jobs.items() if k not in publishing}}
    for path, key, value in walk(checked):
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

    for job_id, job in jobs.items():
        for index, step in enumerate((job or {}).get("steps") or []):
            if action((step or {}).get("uses")) == "actions/checkout":
                persist = (step.get("with") or {}).get("persist-credentials")
                if not is_false(persist):
                    findings.append(
                        f"checks out without persist-credentials: false (jobs.{job_id}.steps[{index}])"
                    )
    return True, list(dict.fromkeys(findings)), exempt


def run(paths):
    failed = 0
    called = pr_called()
    here = os.path.realpath(".")
    for path in paths:
        is_called = os.path.relpath(os.path.realpath(path), here) in called
        try:
            with open(path, encoding="utf-8") as handle:
                on_pr, findings, exempt = check(handle.read(), os.path.basename(path), is_called)
        except (OSError, yaml.YAMLError) as error:
            print(f"FAIL {path}: cannot be read: {error}")
            failed += 1
            continue
        if findings:
            failed += 1
            for finding in findings:
                print(f"FAIL {path}: {finding}")
        elif on_pr and is_called:
            print(f"ok   {path}: called by a pull request workflow; no credentials or publishing")
        elif on_pr and exempt:
            print(f"ok   {path}: runs on pull requests; exempt: {'; '.join(exempt)}")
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
    "secret by index": GOOD.replace("echo ok", "echo ${{ secrets['TOKEN'] }}"),
    "all secrets": GOOD.replace("echo ok", "echo ${{ toJSON(secrets) }}"),
    "workflow-level secret": GOOD.replace("jobs:\n", "env:\n  T: ${{ secrets.TOKEN }}\njobs:\n"),
    "GitHub token": GOOD.replace("echo ok", "echo ${{ github.token }}"),
    "job write permission": GOOD.replace("    runs-on:", "    permissions:\n      packages: write\n    runs-on:"),
    "job write-all": GOOD.replace("    runs-on:", "    permissions: write-all\n    runs-on:"),
    "workflow_run with a secret": GOOD.replace("  pull_request:", "  workflow_run:").replace(
        "echo ok", "echo ${{ secrets.TOKEN }}"
    ),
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


RELEASE_CALLER = """\
on:
  pull_request:
  push:
    branches: [main]
permissions:
  contents: read
jobs:
  release:
    if: github.event_name == 'push' && github.ref == 'refs/heads/main'
    permissions:
      contents: write
      packages: write
    uses: ./.github/workflows/release.yml
"""

RELEASE_SECRETS = """\
    secrets:
      DOCKERHUB_USERNAME: ${{ secrets.DOCKERHUB_USERNAME }}
      DOCKERHUB_TOKEN: ${{ secrets.DOCKERHUB_TOKEN }}
"""

CALLED = GOOD.replace("  pull_request:\n    branches: [main]", "  workflow_call:\n    secrets:\n      TOKEN:\n        required: false")

CALLER = """\
on:
  pull_request:
permissions:
  contents: read
jobs:
  checks:
    uses: ./.github/workflows/called.yml
"""


def called_paths():
    """Lays out a caller, a called workflow, a workflow it calls and an uncalled one."""
    inner = CALLED.replace("  build:", "  inner:")
    outer = CALLER.replace("  pull_request:", "  workflow_call:").replace("called.yml", "inner.yml")
    files = {"main.yml": CALLER, "called.yml": outer, "inner.yml": inner, "spare.yml": CALLED}
    with tempfile.TemporaryDirectory() as root:
        os.makedirs(os.path.join(root, ".github", "workflows"))
        for name, text in files.items():
            with open(os.path.join(root, ".github", "workflows", name), "w", encoding="utf-8") as handle:
                handle.write(text)
        return sorted(pr_called(root))


def release_called_paths(caller):
    """Lays out main.yml with a release job and the release workflow it calls."""
    files = {"main.yml": caller, "release.yml": CALLED.replace("echo ok", "echo ${{ secrets.TOKEN }}")}
    with tempfile.TemporaryDirectory() as root:
        os.makedirs(os.path.join(root, ".github", "workflows"))
        for name, text in files.items():
            with open(os.path.join(root, ".github", "workflows", name), "w", encoding="utf-8") as handle:
                handle.write(text)
        return sorted(pr_called(root))


PUBLISHER = GOOD.replace("  build:\n", """  candidate:
    if: github.event_name == 'push' && github.ref == 'refs/heads/dev-dashboard'
    permissions:
      packages: write
""").replace("push: false", "push: true").replace("echo ok", "echo ${{ secrets.TOKEN }} ${{ github.token }}").replace(
    "      - run:",
    "      - uses: docker/login-action@8aa5831fb8d48d8f76594c7ddde61ae58019f550 # v4.8.0\n      - run:",
)


def self_test():
    failed = 0
    cases = [
        ("dev candidate job on a dev-dashboard push passes", check(PUBLISHER, "main.yml")[1], 0),
        ("dev candidate job also run for pull requests fails", check(PUBLISHER.replace(
            "if: github.event_name == 'push' &&",
            "if: github.event_name == 'pull_request' || github.event_name == 'push' &&"), "main.yml")[1], 5),
        ("dev candidate job on any push fails", check(PUBLISHER.replace(
            " && github.ref == 'refs/heads/dev-dashboard'", ""), "main.yml")[1], 5),
        ("unlisted job with the push condition fails", check(PUBLISHER.replace("  candidate:", "  other:"), "main.yml")[1], 5),
        ("dev candidate job in another workflow fails", check(PUBLISHER, "other.yml")[1], 5),
        ("dev candidate job still keeps no credentials", check(
            PUBLISHER.replace("persist-credentials: false", "persist-credentials: true"), "main.yml")[1], 1),
        ("called workflow passes", check(CALLED, called=True)[1], 0),
        ("called workflow fails on a secret", check(
            CALLED.replace("echo ok", "echo ${{ secrets.TOKEN }}"), called=True)[1], 1),
        ("called workflow fails on a push", check(
            CALLED.replace("push: false", "push: true"), called=True)[1], 1),
        ("release job on a main push passes", check(RELEASE_CALLER, "main.yml")[1], 0),
        ("release job also run for pull requests fails", check(RELEASE_CALLER.replace(
            "if: github.event_name == 'push' &&", "if: github.event_name == 'pull_request' || github.event_name == 'push' &&"),
            "main.yml")[1], 1),
        ("release job on any push fails", check(RELEASE_CALLER.replace(
            " && github.ref == 'refs/heads/main'", ""), "main.yml")[1], 1),
        ("release job in another workflow fails", check(RELEASE_CALLER, "other.yml")[1], 1),
        ("release job passing on the Docker Hub secrets passes", check(
            RELEASE_CALLER + RELEASE_SECRETS, "main.yml")[1], 0),
        ("release job passing on another secret fails", check(
            RELEASE_CALLER + RELEASE_SECRETS + "      OTHER: ${{ secrets.OTHER }}\n", "main.yml")[1], 1),
        ("release job passing on a secret under another name fails", check(
            RELEASE_CALLER + RELEASE_SECRETS.replace("secrets.DOCKERHUB_TOKEN", "secrets.OTHER"), "main.yml")[1], 1),
        ("release job passing on secrets on any push fails", check((RELEASE_CALLER + RELEASE_SECRETS).replace(
            " && github.ref == 'refs/heads/main'", ""), "main.yml")[1], 3),
        ("release job still fails on a secret", check(RELEASE_CALLER.replace(
            "    uses: ./.github/workflows/release.yml", "    uses: ./.github/workflows/release.yml\n    secrets: inherit"),
            "main.yml")[1], 1),
    ]
    for name, findings, expected in cases:
        if len(findings) == expected:
            print(f"ok   {name}")
        else:
            print(f"FAIL {name}: expected {expected} findings, got {findings}")
            failed += 1
    on_pr, findings, _ = check(GOOD)
    if on_pr and not findings:
        print("ok   good workflow passes")
    else:
        print(f"FAIL good workflow: {findings}")
        failed += 1
    if not check(CALLED.replace("echo ok", "echo ${{ secrets.TOKEN }}"))[0]:
        print("ok   uncalled reusable workflow is not checked")
    else:
        print("FAIL uncalled reusable workflow was checked")
        failed += 1
    reached = called_paths()
    expected = [".github/workflows/called.yml", ".github/workflows/inner.yml"]
    if reached == expected:
        print("ok   workflows a pull request calls are found at any depth")
    else:
        print(f"FAIL called workflows: expected {expected}, got {reached}")
        failed += 1
    gated = release_called_paths(RELEASE_CALLER)
    ungated = release_called_paths(RELEASE_CALLER.replace(" && github.ref == 'refs/heads/main'", ""))
    if gated == [] and ungated == [".github/workflows/release.yml"]:
        print("ok   the release workflow called on a main push only is not a pull request call")
    else:
        print(f"FAIL release calls: gated {gated}, ungated {ungated}")
        failed += 1
    on_pr, findings, _ = check(GOOD.replace("  pull_request:", "  push:"))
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
        _, findings, _ = check(text)
        if len(findings) == 1:
            print(f"ok   {name}: {findings[0]}")
        else:
            print(f"FAIL {name}: expected one finding, got {findings}")
            failed += 1
    total = len(BAD) + 5 + len(cases)
    print(f"{total - failed} passed, {failed} failed")
    return 1 if failed else 0


args = sys.argv[1:]
sys.exit(self_test() if args == ["--self-test"] else run(args))
PY
