// Tests for scripts/version.mjs: the version a dev candidate is built as and
// a release is tagged with, worked out from the release tags and the
// Conventional Commits since the latest stable one.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  assertMajorAllowed, bumpLevel, computeVersion, latestStable, readRange,
} from './version.mjs';

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..');
const SCRIPT = join(ROOT, 'scripts/version.mjs');
const PRINT = join(ROOT, 'scripts/print-version.mjs');
const TAGS = ['v3.0.0', 'v3.1.0', 'v3.1.1'];

test('no stable tag gives the initial version', () => {
  assert.equal(latestStable([]), null);
  assert.equal(computeVersion([], ['feat: first']), 'v0.1.0');
  assert.equal(computeVersion(['v1.0.0-rc.1', 'release-2'], ['fix: x'], { initial: 'v1.0.0' }), 'v1.0.0');
});

test('prerelease and non-v tags are ignored', () => {
  assert.equal(latestStable(['v3.1.1', 'v3.2.0-rc.1', '3.9.0', 'v4.0.0-beta', 'contract-v1.0.0', 'v3.1']), 'v3.1.1');
  assert.equal(computeVersion([...TAGS, 'v3.2.0-rc.1', '9.0.0'], ['fix: a']), 'v3.1.2');
});

test('versions sort by number, not as text', () => {
  assert.equal(latestStable(['v9.9.9', 'v10.0.0', 'v2.0.0']), 'v10.0.0');
  assert.equal(latestStable(['v1.10.0', 'v1.9.9']), 'v1.10.0');
  assert.equal(latestStable(['v1.0.10', 'v1.0.9']), 'v1.0.10');
});

test('a fix bumps the patch, a feature the minor', () => {
  assert.equal(computeVersion(TAGS, ['fix(agent): handle ipv6 hosts']), 'v3.1.2');
  assert.equal(computeVersion(TAGS, ['fix: a', 'feat(ui): b', 'docs: c']), 'v3.2.0');
});

test('a ! after the type or a BREAKING CHANGE footer bumps the major', () => {
  assert.equal(computeVersion(TAGS, ['fix: a', 'feat!: drop the v3 routes']), 'v4.0.0');
  assert.equal(computeVersion(TAGS, ['feat(cli)!: scoped tokens']), 'v4.0.0');
  assert.equal(computeVersion(TAGS, ['chore: tidy\n\nBREAKING CHANGE: the old setting is gone']), 'v4.0.0');
  assert.equal(computeVersion(TAGS, ['chore: tidy\n\nBREAKING-CHANGE: the old setting is gone']), 'v4.0.0');
});

test('BREAKING CHANGE in the subject only is not major', () => {
  assert.equal(bumpLevel(['fix: note the BREAKING CHANGE: wording in the docs']), 'patch');
  assert.equal(bumpLevel(['feat: say BREAKING CHANGE in a title\n\nNo footer here.']), 'minor');
});

test('an unconventional subject counts as a patch and is reported', () => {
  const seen = [];
  const level = bumpLevel(['Update README', 'docs: x'], { onUnconventional: (s) => seen.push(s) });
  assert.equal(level, 'patch');
  assert.deepEqual(seen, ['Update README']);
  assert.equal(computeVersion(TAGS, ['Merge branch main', 'feat: y'], { onUnconventional: () => {} }), 'v3.2.0');
});

test('an empty range throws', () => {
  assert.throws(() => computeVersion(TAGS, []), /no commits/);
  assert.throws(() => bumpLevel([]), /no commits/);
});

test('the major guard needs RELEASE_ALLOW_MAJOR for a new major', () => {
  assert.throws(() => assertMajorAllowed({ version: 'v4.0.0', last: 'v3.1.1' }),
    /Set repository variable RELEASE_ALLOW_MAJOR=4 to allow/);
  assert.throws(() => assertMajorAllowed({ version: 'v4.0.0', last: 'v3.1.1', allowMajor: '5' }),
    /RELEASE_ALLOW_MAJOR=4/);
  assert.doesNotThrow(() => assertMajorAllowed({ version: 'v4.0.0', last: 'v3.1.1', allowMajor: '4' }));
  assert.doesNotThrow(() => assertMajorAllowed({ version: 'v4.0.0', last: 'v3.1.1', allowMajor: 4 }));
  assert.doesNotThrow(() => assertMajorAllowed({ version: 'v3.2.0', last: 'v3.1.1' }));
  assert.doesNotThrow(() => assertMajorAllowed({ version: 'v0.1.0', last: null }));
});

test('readRange reads the tags and the non-merge commits since the latest stable tag', () => {
  const calls = [];
  const git = (args) => {
    calls.push(args.join(' '));
    if (args[0] === 'tag') return 'v3.1.0\nv3.1.1\nv3.2.0-rc.1\n';
    return 'feat(ui): a\n\nbody\n\0\nfix: b\n\0\n';
  };
  const range = readRange(git, 'abc123');
  assert.equal(range.last, 'v3.1.1');
  assert.deepEqual(range.messages, ['feat(ui): a\n\nbody', 'fix: b']);
  assert.ok(calls.includes('log --no-merges --format=%B%x00 v3.1.1..abc123'), calls.join(' | '));
});

// A throwaway repository: v3.1.1 tagged, then commits on top.
function repository(messages) {
  const dir = mkdtempSync(join(tmpdir(), 'version-test-'));
  const git = (...args) => execFileSync('git', args, {
    cwd: dir,
    encoding: 'utf8',
    env: {
      ...process.env,
      GIT_CONFIG_GLOBAL: '/dev/null',
      GIT_CONFIG_NOSYSTEM: '1',
      GIT_AUTHOR_NAME: 'test',
      GIT_AUTHOR_EMAIL: 'test@example.invalid',
      GIT_COMMITTER_NAME: 'test',
      GIT_COMMITTER_EMAIL: 'test@example.invalid',
    },
  });
  git('init', '-q', '-b', 'main');
  let n = 0;
  const commit = (message) => {
    writeFileSync(join(dir, 'file.txt'), `${n++}\n`);
    git('add', 'file.txt');
    git('commit', '-q', '--no-verify', '-m', message);
  };
  commit('feat: v3');
  git('tag', 'v3.1.1');
  for (const message of messages) commit(message);
  return { dir, git };
}

test('the command prints the tag and enforces the major guard', () => {
  const { dir, git } = repository(['fix: a', 'feat(agent)!: b']);
  try {
    const head = git('rev-parse', 'HEAD').trim();
    const env = { ...process.env, RELEASE_ALLOW_MAJOR: '' };
    const refused = spawnSync(process.execPath, [SCRIPT, '--source', head], { cwd: dir, encoding: 'utf8', env });
    assert.equal(refused.status, 1, refused.stdout + refused.stderr);
    assert.match(refused.stderr, /RELEASE_ALLOW_MAJOR=4/);
    assert.doesNotMatch(refused.stdout, /tag=/);
    const allowed = spawnSync(process.execPath, [SCRIPT, '--source', head], {
      cwd: dir, encoding: 'utf8', env: { ...env, RELEASE_ALLOW_MAJOR: '4' },
    });
    assert.equal(allowed.status, 0, allowed.stderr);
    assert.equal(allowed.stdout, 'tag=v4.0.0\n');
    const printed = spawnSync(process.execPath, [PRINT, head], { cwd: dir, encoding: 'utf8' });
    assert.equal(printed.status, 0, printed.stderr);
    assert.deepEqual(JSON.parse(printed.stdout), { last: 'v3.1.1', source: head, commits: 2, version: 'v4.0.0' });
    const usage = spawnSync(process.execPath, [SCRIPT], { cwd: dir, encoding: 'utf8' });
    assert.equal(usage.status, 2);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('the command fails when nothing was committed since the latest release', () => {
  const { dir, git } = repository([]);
  try {
    const head = git('rev-parse', 'HEAD').trim();
    const result = spawnSync(process.execPath, [SCRIPT, '--source', head], { cwd: dir, encoding: 'utf8' });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /no commits/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
