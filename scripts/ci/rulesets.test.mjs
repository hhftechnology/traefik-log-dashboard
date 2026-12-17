// Tests for the branch and tag rulesets in .github/rulesets/.
//
// The rulesets are written here and applied by the repository owner with
// scripts/ci/apply-rulesets.sh. These tests check that:
//   - dev-dashboard and main change only through pull requests, cannot be
//     deleted or force-pushed, and nobody can bypass the rules;
//   - dev-dashboard is squash-only with strict (up-to-date) checks, and main
//     is merge-only with non-strict checks and requires promotion-source;
//   - release tags (v*) cannot be deleted or moved, while creating them stays
//     open for the release job;
//   - every required check name is one GitHub really shows on a pull request
//     (scripts/ci/testdata/check-names.json, read from a real run) and one the
//     workflows still produce, so a renamed or removed job, or a new matrix
//     entry, fails here before the ruleset would block every merge.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = join(HERE, '..', '..');
const RULESETS = join(ROOT, '.github', 'rulesets');
const WORKFLOWS = join(ROOT, '.github', 'workflows');

const readJSON = (path) => JSON.parse(readFileSync(path, 'utf8'));
const ruleset = (name) => readJSON(join(RULESETS, `${name}.json`));
const RECORDED = readJSON(join(HERE, 'testdata', 'check-names.json'));

// Check-run names produced by one workflow file. Each job's `name:` is
// expanded over its matrix (a plain list `key: [a, b]` or `include:` entries),
// and prefixed with the caller's job id when the workflow is reusable.
function jobNames(file, prefix = '') {
  const lines = readFileSync(join(WORKFLOWS, file), 'utf8').split('\n');
  const start = lines.findIndex((l) => l === 'jobs:');
  assert.notEqual(start, -1, `${file} has no jobs block`);
  const jobs = [];
  let job = null;
  for (const line of lines.slice(start + 1)) {
    if (/^\S/.test(line)) break;
    const id = line.match(/^ {2}([A-Za-z0-9_-]+):\s*$/);
    if (id) {
      job = { id: id[1], name: id[1], matrix: {}, include: [] };
      jobs.push(job);
      continue;
    }
    if (!job) continue;
    const name = line.match(/^ {4}name:\s*(.+?)\s*$/);
    if (name) job.name = name[1].replace(/^(['"])(.*)\1$/, '$2');
    const list = line.match(/^ {8}([A-Za-z0-9_-]+):\s*\[(.*)\]\s*$/);
    if (list) job.matrix[list[1]] = list[2].split(',').map((v) => v.trim()).filter(Boolean);
    // An include-only matrix runs one job per entry, so its keys are kept
    // together rather than crossed with each other.
    const entry = line.match(/^ {10}- ([A-Za-z0-9_-]+):\s*(\S+)\s*$/);
    if (entry) job.include.push({ [entry[1]]: entry[2] });
    const more = line.match(/^ {12}([A-Za-z0-9_-]+):\s*(\S+)\s*$/);
    if (more && job.include.length) job.include.at(-1)[more[1]] = more[2];
  }
  const names = [];
  for (const { name, matrix, include } of jobs) {
    const keys = [...name.matchAll(/\$\{\{\s*matrix\.([A-Za-z0-9_-]+)\s*\}\}/g)].map((m) => m[1]);
    if (keys.length && include.length && !Object.keys(matrix).length) {
      for (const values of include) {
        let n = name;
        for (const key of keys) {
          assert.ok(values[key], `${file}: an include entry of "${name}" has no ${key}`);
          n = n.replace(new RegExp(`\\$\\{\\{\\s*matrix\\.${key}\\s*\\}\\}`, 'g'), values[key]);
        }
        names.push(prefix + n);
      }
      continue;
    }
    let expanded = [name];
    for (const key of new Set(keys)) {
      assert.ok(matrix[key]?.length, `${file}: cannot expand matrix.${key} in "${name}"`);
      expanded = expanded.flatMap((n) => matrix[key].map((v) =>
        n.replace(new RegExp(`\\$\\{\\{\\s*matrix\\.${key}\\s*\\}\\}`, 'g'), v)));
    }
    names.push(...expanded.map((n) => prefix + n));
  }
  return names;
}

// The caller job id in main.yml that runs checks.yml, which GitHub puts in
// front of every called job's name ("checks / go (agent)").
function callerPrefix() {
  const text = readFileSync(join(WORKFLOWS, 'main.yml'), 'utf8');
  const m = text.match(/^ {2}([A-Za-z0-9_-]+):\s*\n(?: {4}.*\n)*? {4}uses: \.\/\.github\/workflows\/checks\.yml/m);
  assert.ok(m, 'main.yml does not call checks.yml');
  return `${m[1]} / `;
}

const WORKFLOW_NAMES = new Set([
  ...jobNames('checks.yml', callerPrefix()),
  ...jobNames('policy.yml'),
]);

// Jobs whose every run (every matrix entry) must be required on both branches.
const CHECK_JOBS = ['guard', 'go', 'web', 'images', 'contract', 'gate'];
const variants = (job) => [...WORKFLOW_NAMES].filter((n) =>
  n === `checks / ${job}` || n.startsWith(`checks / ${job} (`));

const rule = (set, type) => set.rules.find((r) => r.type === type);
const contexts = (set) => rule(set, 'required_status_checks').parameters.required_status_checks;

function branchBasics(set, ref) {
  assert.equal(set.target, 'branch');
  assert.equal(set.enforcement, 'active');
  assert.deepEqual(set.conditions.ref_name.include, [ref]);
  assert.deepEqual(set.conditions.ref_name.exclude, []);
  assert.deepEqual(set.bypass_actors, [], 'nobody may bypass the rules');
  assert.ok(rule(set, 'deletion'), 'the branch cannot be deleted');
  assert.ok(rule(set, 'non_fast_forward'), 'the branch cannot be force-pushed');
  const pr = rule(set, 'pull_request');
  assert.ok(pr, 'changes arrive by pull request only');
  assert.equal(pr.parameters.required_approving_review_count, 0, 'single maintainer: no approval count');
  const names = contexts(set).map((c) => c.context);
  assert.equal(new Set(names).size, names.length, 'no required check is listed twice');
  for (const c of contexts(set)) {
    assert.equal(c.integration_id, RECORDED.integration_id,
      `${c.context} must come from the GitHub Actions app, so a status from anywhere else cannot satisfy it`);
  }
  for (const job of CHECK_JOBS) {
    const all = variants(job);
    assert.ok(all.length, `the workflows have no checks / ${job} job`);
    for (const name of all) assert.ok(names.includes(name), `${ref} must require ${name}`);
  }
  assert.ok(names.includes('attribution'), `${ref} must require attribution`);
  return names;
}

test('the recorded check names are the ones the workflows produce', () => {
  assert.match(RECORDED.source, /pull request #\d+/);
  assert.deepEqual([...RECORDED.names].sort(), [...WORKFLOW_NAMES].sort(),
    'refresh scripts/ci/testdata/check-names.json from a real pull request run ' +
    '(scripts/ci/apply-rulesets.sh --check-names <pr>) after changing job names or matrices');
});

test('every required check is a recorded check name', () => {
  for (const name of ['dev-dashboard', 'main']) {
    for (const { context } of contexts(ruleset(name))) {
      assert.ok(RECORDED.names.includes(context), `${name}.json requires "${context}", which no pull request run shows`);
    }
  }
});

test('dev-dashboard: pull requests only, squash only, strict checks', () => {
  const set = ruleset('dev-dashboard');
  const names = branchBasics(set, 'refs/heads/dev-dashboard');
  assert.deepEqual(rule(set, 'pull_request').parameters.allowed_merge_methods, ['squash']);
  assert.equal(rule(set, 'required_status_checks').parameters.strict_required_status_checks_policy, true);
  assert.ok(names.includes('pr-title'), 'dev-dashboard must require pr-title');
  assert.ok(!names.includes('promotion-source'), 'promotion-source is skipped on dev-dashboard pull requests');
});

test('main: pull requests from dev-dashboard only, merge commits only, non-strict checks', () => {
  const set = ruleset('main');
  const names = branchBasics(set, 'refs/heads/main');
  assert.deepEqual(rule(set, 'pull_request').parameters.allowed_merge_methods, ['merge']);
  // Strict would block every release after the first: main's merge commit
  // can never be brought back into dev-dashboard (see .github/rulesets/README.md).
  assert.equal(rule(set, 'required_status_checks').parameters.strict_required_status_checks_policy, false);
  assert.ok(names.includes('promotion-source'), 'main must require promotion-source');
});

test('release tags cannot be deleted or moved, and can still be created', () => {
  const set = ruleset('release-tags');
  assert.equal(set.target, 'tag');
  assert.equal(set.enforcement, 'active');
  assert.deepEqual(set.conditions.ref_name.include, ['refs/tags/v*']);
  assert.deepEqual(set.bypass_actors, []);
  const types = set.rules.map((r) => r.type).sort();
  assert.deepEqual(types, ['deletion', 'non_fast_forward', 'update']);
  assert.ok(!types.includes('creation'), 'the release job creates tags');
});
