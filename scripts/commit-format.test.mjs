// Tests for scripts/commit-format.mjs, and that it and the commit-msg hook
// accept and reject the same subjects.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { checkTitle, HEADER, SCOPES, TYPES } from './commit-format.mjs';

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..');
const SCRIPT = join(ROOT, 'scripts/commit-format.mjs');

const VALID = [
  'feat(server)!: replace the Node server',
  'fix(agent): handle ipv6 hosts',
  'chore(deps): update module golang.org/x/net to v0.40.0',
  'chore(deps): update actions/checkout action to v7.1.0',
  'ci(release): check pull request titles',
  'docs: explain the install steps',
  'refactor(ui)!: drop the old chart palette',
  'test(api-v1): cover the token routes',
];
const INVALID = [
  'Update README',
  'feat: ',
  'feat:',
  'feat:  leading space',
  'Feat(x): y',
  'feat(Server): upper-case scope',
  'feat(): empty scope',
  'feat(x) : space before colon',
  'feature(ui): unknown type',
  'fix(agent):no space',
  'fixup! fix(agent): handle ipv6 hosts',
  '',
];

test('valid titles pass and invalid ones fail', () => {
  for (const title of VALID) assert.equal(checkTitle(title).ok, true, title);
  for (const title of INVALID) assert.equal(checkTitle(title).ok, false, JSON.stringify(title));
});

test('a scope outside the contributor list passes with a warning', () => {
  const r = checkTitle('docs(changelog): record the fix');
  assert.equal(r.ok, true);
  assert.equal(r.warnings.length, 1);
  assert.deepEqual(checkTitle('fix(agent): x').warnings, []);
  assert.ok(SCOPES.includes('deps') && TYPES.includes('revert'));
});

test('breaking changes and reverts are read', () => {
  assert.equal(checkTitle('feat(server)!: replace the Node server').breaking, true);
  assert.equal(checkTitle('fix(agent): x').breaking, false);
  assert.equal(checkTitle('Revert "feat(ui): add the map"').ok, true);
  assert.equal(checkTitle('Merge branch dev-dashboard into v4/x').ok, false);
});

test('the commit-msg hook and this regex agree on every fixture', () => {
  // The hook's own regex, read from the hook so a change there shows here.
  const hookRe = execFileSync('bash', ['-c',
    'eval "$(grep -E "^(types|subject_re)=" "$1")"; printf %s "$subject_re"', 'x',
    join(ROOT, '.githooks/commit-msg')], { encoding: 'utf8' });
  assert.ok(hookRe.length > 0, 'subject_re not found in the hook');
  for (const title of [...VALID, ...INVALID]) {
    const hook = spawnSync('grep', ['-Eq', '--', hookRe], { input: `${title}\n` }).status === 0;
    assert.equal(HEADER.test(title), hook, `hook and HEADER differ on ${JSON.stringify(title)}`);
  }
});

test('the command line exits 0 for a valid title and 1 for an invalid one', () => {
  const run = (...args) => spawnSync(process.execPath, [SCRIPT, ...args], { encoding: 'utf8', env: {} });
  assert.equal(run('--check', 'fix(agent): x').status, 0);
  const bad = run('--check', 'Update README');
  assert.equal(bad.status, 1);
  assert.match(bad.stderr, /type\(scope\): description/);
  assert.equal(run('--check').status, 2);
  assert.equal(run('fix(agent): x').status, 2);
});
