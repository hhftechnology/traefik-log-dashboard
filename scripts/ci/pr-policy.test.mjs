// Tests for scripts/ci/attribution.sh and scripts/ci/promotion-source.sh.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync, execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const HERE = dirname(fileURLToPath(import.meta.url));
const ATTRIBUTION = join(HERE, 'attribution.sh');
const PROMOTION = join(HERE, 'promotion-source.sh');
// Built in parts so the tree-wide attribution check does not match the fixtures.
const TRAILER = ['Co', 'Authored', 'By'].join('-');
const GENERATED = ['Generated', 'with'].join(' ');
const OWNER = { name: 'hhftechnology', email: 'discourse@hhf.technology' };

// A scratch repository; commit() takes the message and optional identities.
function scratch(t) {
  const dir = mkdtempSync(join(tmpdir(), 'pr-policy-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const git = (args, env = {}) => execFileSync('git', args, {
    cwd: dir, encoding: 'utf8', env: { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1', ...env },
  }).trim();
  git(['init', '-q', '-b', 'main']);
  let n = 0;
  const commit = (message, author = OWNER, committer = author) => {
    writeFileSync(join(dir, 'f'), String(n++));
    git(['add', 'f']);
    git(['commit', '-q', '-m', message], {
      GIT_AUTHOR_NAME: author.name, GIT_AUTHOR_EMAIL: author.email,
      GIT_COMMITTER_NAME: committer.name, GIT_COMMITTER_EMAIL: committer.email,
    });
    return git(['rev-parse', 'HEAD']);
  };
  const base = commit('chore(repo): start');
  return { dir, commit, base };
}

function run(cwd, args, { input = '', env = {} } = {}) {
  return spawnSync('bash', [ATTRIBUTION, ...args], {
    cwd, input, encoding: 'utf8', env: { PATH: process.env.PATH, GIT_CONFIG_GLOBAL: '/dev/null', ...env },
  });
}

test('commits by the project identity pass, including GitHub merges', (t) => {
  const { dir, commit, base } = scratch(t);
  commit('fix(agent): handle ipv6 hosts');
  commit('feat(ui): add the map', { name: 'HHF Technology', email: OWNER.email },
    { name: 'GitHub', email: 'noreply@github.com' });
  const r = run(dir, ['--range', `${base}..HEAD`]);
  assert.equal(r.status, 0, r.stderr);
});

test('any other author or committer fails, naming only the commit', (t) => {
  for (const [author, committer] of [
    [{ name: 'someone', email: 'someone@example.com' }, OWNER],
    [{ name: 'hhftechnology', email: 'other@example.com' }, OWNER],
    [OWNER, { name: 'someone', email: 'someone@example.com' }],
    [{ name: 'GitHub', email: 'noreply@github.com' }, OWNER],
  ]) {
    const { dir, commit, base } = scratch(t);
    const sha = commit('fix(agent): x', author, committer);
    const r = run(dir, ['--range', `${base}..HEAD`]);
    assert.equal(r.status, 1, `${author.name} / ${committer.name}`);
    assert.match(r.stderr, new RegExp(`commit ${sha.slice(0, 12)}: the (author|committer) is not`));
    assert.doesNotMatch(r.stderr, /someone@example|other@example/);
  }
});

test('a commit accepted by its full hash skips only the identity check', (t) => {
  const { dir, commit, base } = scratch(t);
  const other = { name: 'someone', email: 'someone@example.com' };
  const old = commit('fix(agent): x', other);
  const list = join(dir, 'accepted.txt');
  const check = (lines) => {
    writeFileSync(list, lines);
    return run(dir, ['--range', `${base}..HEAD`], { env: { ACCEPTED_COMMITS: list } });
  };
  assert.equal(check(`${old} identity\n`).status, 0);
  assert.equal(check(`${old} message\n`).status, 1);
  assert.equal(check(`${old.slice(0, 12)} identity\n`).status, 1);
  const trailer = commit(`fix(agent): y\n\n${TRAILER}: Someone <someone@example.com>`, other);
  const r = check(`${old} identity\n${trailer} identity\n`);
  assert.equal(r.status, 1);
  assert.match(r.stderr, /has a co-author trailer/);
  assert.doesNotMatch(r.stderr, /identity\.$/m);
});

test('a co-author trailer or a generator line fails without echoing the message', (t) => {
  const { dir, commit, base } = scratch(t);
  const a = commit(`fix(agent): x\n\n${TRAILER}: Someone <someone@example.com>`);
  const b = commit(`fix(agent): y\n\n_${GENERATED} some tool_`);
  const r = run(dir, ['--range', `${base}..HEAD`]);
  assert.equal(r.status, 1);
  assert.match(r.stderr, new RegExp(`commit ${a.slice(0, 12)}: the message has a co-author trailer`));
  assert.match(r.stderr, new RegExp(`commit ${b.slice(0, 12)}: the message has a line that credits a generator`));
  assert.doesNotMatch(r.stderr, /someone@example|some tool/);
});

test('ATTRIBUTION_WORDS adds words, without case', (t) => {
  const { dir, commit, base } = scratch(t);
  commit('docs(repo): written with HelperBot');
  assert.equal(run(dir, ['--range', `${base}..HEAD`]).status, 0);
  const env = { ATTRIBUTION_WORDS: '# words\n\\bhelperbot\\b\n' };
  const r = run(dir, ['--range', `${base}..HEAD`], { env });
  assert.equal(r.status, 1);
  assert.match(r.stderr, /uses a word listed in ATTRIBUTION_WORDS/);
  const bad = run(dir, ['--range', `${base}..HEAD`], { env: { ATTRIBUTION_WORDS: '(' } });
  assert.equal(bad.status, 1);
  assert.match(bad.stderr, /invalid pattern/);
});

test('pull request text is checked from standard input', (t) => {
  const { dir } = scratch(t);
  assert.equal(run(dir, ['--text', 'The title'], { input: 'fix(agent): x' }).status, 0);
  const body = run(dir, ['--text', 'The description'], { input: `Fixes it.\n\n---\n_${GENERATED} Some Tool_\n` });
  assert.equal(body.status, 1);
  assert.match(body.stderr, /^The description has a line that credits a generator\.$/m);
  assert.doesNotMatch(body.stderr, /Some Tool|Allowed identities/);
  assert.equal(run(dir, ['--text']).status, 2);
  assert.equal(run(dir, ['--other', 'x']).status, 2);
});

test('pull requests into main come only from dev-dashboard in this repository', () => {
  const promo = (ref, repo) => spawnSync('bash', [PROMOTION], {
    encoding: 'utf8', env: { PATH: process.env.PATH, HEAD_REF: ref, HEAD_REPO: repo, GITHUB_REPOSITORY: 'o/r' },
  }).status;
  assert.equal(promo('dev-dashboard', 'o/r'), 0);
  assert.equal(promo('v4/T22.3-guard-ci', 'o/r'), 1);
  assert.equal(promo('dev-agent', 'o/r'), 1);
  assert.equal(promo('dev-dashboard', 'fork/r'), 1);
  assert.equal(promo('', 'o/r'), 2);
});
