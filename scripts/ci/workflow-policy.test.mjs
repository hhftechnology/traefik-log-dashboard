// Tests for scripts/ci/workflow-policy.mjs: each rule against a small
// workflow that breaks it, and the repository's own workflows.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { checkWorkflow, checkPaths } from './workflow-policy.mjs';

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '../..');
const SHA = 'a'.repeat(40);
const STEP = 'echo checked # git push in a comment is not a command';

const clean = `name: Clean
on:
  pull_request:
    branches: [dev-dashboard]
permissions:
  contents: read
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@${SHA} # v7.0.1
        with:
          persist-credentials: false
      - uses: ./.github/actions/local
      - run: ${STEP}
`;

const findings = (text) => checkWorkflow('w.yml', text);

test('a clean workflow passes', () => {
  assert.deepEqual(findings(clean), []);
});

test('git push, git tag and writing API calls fail outside release jobs', () => {
  for (const cmd of ['git push origin HEAD:main', 'git tag v1.2.3', 'gh api -X POST repos/o/r/git/refs',
    'gh api --method DELETE repos/o/r/git/refs/tags/x']) {
    const f = findings(clean.replace(STEP, cmd));
    assert.equal(f.length, 1, cmd);
    assert.match(f[0], /job build pushes, tags or writes/);
  }
  assert.deepEqual(findings(clean.replace('  build:', '  release:').replace(STEP, 'git tag v1.2.3')), []);
  assert.match(findings(clean.replace('  build:', '  tag:').replace(STEP, 'git tag v1.2.3')).join('\n'), /job tag pushes, tags or writes/);
  assert.deepEqual(findings(clean.replace(STEP, 'gh api repos/o/r')), []);
});

test('pull_request_target and workflow_run fail', () => {
  assert.match(findings(clean.replace('  pull_request:', '  pull_request_target:')).join('\n'),
    /pull_request_target trigger/);
  assert.match(findings(clean.replace('on:\n  pull_request:\n    branches: [dev-dashboard]', 'on: [push, workflow_run]')).join('\n'),
    /workflow_run trigger/);
});

test('an action referenced by tag or branch fails', () => {
  for (const ref of ['actions/checkout@v7', `actions/checkout@${SHA}`, 'actions/checkout@main # v7.0.1',
    `actions/checkout@${SHA.slice(0, 7)} # v7.0.1`]) {
    const f = findings(clean.replace(`actions/checkout@${SHA} # v7.0.1`, ref));
    assert.equal(f.length, 1, ref);
    assert.match(f[0], /not pinned/);
  }
  const shared = `on:
  issues:
    types: [opened]
jobs:
  sync:
    uses: hhftechnology/.github/.github/workflows/forum-sync.yml@main
`;
  assert.deepEqual(findings(shared), []);
  assert.match(findings(shared.replace('hhftechnology/', 'someone/')).join('\n'), /not pinned/);
  assert.deepEqual(findings(clean.replace(`actions/checkout@${SHA} # v7.0.1`, `docker://alpine@sha256:${'b'.repeat(64)}`)), []);
});

test('write access fails outside the publishing jobs and at the top level', () => {
  const jobWrite = clean.replace('    runs-on: ubuntu-latest', '    permissions:\n      contents: write\n    runs-on: ubuntu-latest');
  assert.match(findings(jobWrite).join('\n'), /job build asks for contents: write/);
  // In a workflow a pull request starts, release writes only on a push to main.
  const mainGate = "    if: github.event_name == 'push' && github.ref == 'refs/heads/main'\n";
  assert.deepEqual(findings(jobWrite.replace('  build:\n', `  release:\n${mainGate}`)), []);
  assert.match(findings(jobWrite.replace('  build:', '  release:')).join('\n'), /job release asks for contents: write/);
  assert.match(findings(jobWrite.replace('  build:\n', "  release:\n    if: github.event_name == 'pull_request' || github.ref == 'refs/heads/main'\n")).join('\n'),
    /job release asks for contents: write/);
  // Outside a pull request workflow, release may write; the old tag job may not.
  const pushOnlyFlow = jobWrite.replace('  pull_request:\n    branches: [dev-dashboard]', '  workflow_call:');
  assert.deepEqual(findings(pushOnlyFlow.replace('  build:', '  release:')), []);
  assert.match(findings(pushOnlyFlow.replace('  build:', '  tag:')).join('\n'), /job tag asks for contents: write/);
  // A dev candidate job may publish packages but never write contents.
  const devGate = "    if: github.event_name == 'push' && github.ref == 'refs/heads/dev-dashboard'\n";
  assert.match(findings(jobWrite.replace('  build:\n', `  publish-dev:\n${devGate}`)).join('\n'), /job publish-dev asks for contents: write/);
  const top = (perms) => findings(clean.replace('permissions:\n  contents: read', perms)).join('\n');
  assert.match(top('permissions:\n  packages: write'), /the top level asks for packages: write/);
  assert.match(top('permissions: write-all'), /write-all/);
  assert.match(top('permissions: { contents: write }'), /the top level asks for contents: write/);
  assert.equal(top('permissions:\n  contents: read\n  pull-requests: write'), '');
});

test('the release job may pass on only the two Docker Hub secrets, on a push to main', () => {
  const gate = "    if: github.event_name == 'push' && github.ref == 'refs/heads/main'\n";
  const caller = (line, condition = gate, job = 'release') => `on:
  pull_request:
  push:
    branches: [main]
permissions:
  contents: read
jobs:
  ${job}:
${condition}    uses: ./.github/workflows/release.yml
    secrets:
      ${line}
`;
  const user = 'DOCKERHUB_USERNAME: ${{ secrets.DOCKERHUB_USERNAME }}';
  const token = 'DOCKERHUB_TOKEN: ${{ secrets.DOCKERHUB_TOKEN }}';
  assert.deepEqual(findings(caller(user)), []);
  assert.deepEqual(findings(caller(token)), []);
  for (const text of [
    caller('OTHER: ${{ secrets.OTHER }}'),
    caller('DOCKERHUB_USERNAME: ${{ secrets.DOCKERHUB_TOKEN }}'),
    caller(token, ''),
    caller(token, "    if: github.event_name == 'push'\n"),
    caller(token, gate, 'build'),
    caller(token).replace(`secrets:\n      ${token}`, 'secrets: inherit'),
  ]) {
    assert.match(findings(text).join('\n'), /reads a secret/, text);
  }
});

test('a secret in a workflow that a pull request starts fails', () => {
  const secret = clean.replace(STEP, 'echo "${{ secrets.TOKEN }}"');
  assert.match(findings(secret).join('\n'), /reads a secret/);
  assert.deepEqual(findings(secret.replace('  pull_request:\n    branches: [dev-dashboard]', '  push:\n    branches: [main]')), []);
});

test('a dev candidate job may read a secret and write only when it runs on a dev-dashboard push alone', () => {
  const gate = "    if: github.event_name == 'push' && github.ref == 'refs/heads/dev-dashboard'\n";
  const job = (name, cond) => clean
    .replace('  build:\n', `  ${name}:\n${cond}`)
    .replace('    runs-on: ubuntu-latest', '    permissions:\n      packages: write\n    runs-on: ubuntu-latest')
    .replace(STEP, 'echo "${{ secrets.DOCKERHUB_TOKEN }}"');
  for (const name of ['candidate', 'cli-dist', 'publish-dev']) {
    assert.deepEqual(findings(job(name, gate)), [], name);
  }
  const ungated = findings(job('candidate', '')).join('\n');
  assert.match(ungated, /job candidate reads a secret/);
  assert.match(ungated, /job candidate asks for packages: write/);
  const prToo = findings(job('candidate', "    if: github.event_name == 'pull_request' || github.ref == 'refs/heads/dev-dashboard'\n")).join('\n');
  assert.match(prToo, /job candidate reads a secret/);
  assert.match(findings(job('candidate', "    if: github.event_name == 'push'\n")).join('\n'), /reads a secret/);
  assert.match(findings(job('images', gate)).join('\n'), /job images reads a secret/);
});

test("the repository's own workflows are clean", () => {
  assert.deepEqual(checkPaths([join(ROOT, '.github/workflows')]), []);
});
