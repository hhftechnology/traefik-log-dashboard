// Tests for the dependency checks: security floors, the audit and license
// gates and their exceptions. Built-ins only.
//
//   node --test scripts/ci/floors.test.mjs
//
// Fixtures live in scripts/ci/testdata. Their files end in .fixture (a
// Dockerfile is docker.fixture, and a leading dot is spelt dot-) so the
// repository's own checks and the path guard never read them; each test
// copies a fixture into a temporary folder under its real file names.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { cpSync, mkdtempSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { checkModulesState, checkTree, compareVersions, packageViolation } from './floors.mjs';
import { auditFindings } from './audit.mjs';
import { allowed, goFindings, pnpmFindings } from './licenses.mjs';
import { applyExceptions, isDate } from './exceptions.mjs';
import { imageExceptions, imageFindings } from './image-findings.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const testdata = join(here, 'testdata');
const floors = JSON.parse(readFileSync(join(here, 'floors.json'), 'utf8'));
const policy = { ...JSON.parse(readFileSync(join(here, 'license-policy.json'), 'utf8')), ownModules: ['example.com/own'] };
const fixture = (path) => readFileSync(join(testdata, path), 'utf8');

function restore(dir) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) restore(path);
    else if (entry.name === 'docker.fixture') renameSync(path, join(dir, 'Dockerfile'));
    else if (entry.name.endsWith('.fixture')) {
      renameSync(path, join(dir, entry.name.slice(0, -'.fixture'.length).replace(/^dot-/, '.')));
    }
  }
}

function floorsOf(name) {
  const dir = mkdtempSync(join(tmpdir(), 'floors-'));
  try {
    cpSync(join(testdata, 'floors', name), dir, { recursive: true });
    restore(dir);
    return checkTree(dir, floors).map((f) => f.key);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

test('versions compare numerically and a pre-release sorts first', () => {
  assert.equal(compareVersions('1.27.5', '1.27.10'), -1);
  assert.equal(compareVersions('8.4.0-beta.1', '8.4.0'), -1);
  assert.equal(compareVersions('12.29.0', '12.29.0'), 0);
  assert.equal(compareVersions('1.28', '1.27.5'), 1);
});

test('the legacy dashboard toolchain fails its floors', () => {
  assert.deepEqual(floorsOf('legacy-lock').sort(), [
    'pnpm-lock.yaml: esbuild@0.21.5',
    'pnpm-lock.yaml: vite@5.4.21',
    'pnpm-lock.yaml: vitest@2.1.9',
  ]);
});

test('a go directive below the Go floor fails', () => {
  assert.deepEqual(floorsOf('old-go'), ['go.mod: go 1.23.0']);
});

test('a builder image without a digest and below the Go floor fails', () => {
  assert.deepEqual(floorsOf('unpinned-image').sort(), [
    'Dockerfile: FROM golang:1.23-alpine',
    'Dockerfile: FROM golang:1.23-alpine',
  ]);
});

test('react-server-dom-webpack below its patched release fails (#143)', () => {
  assert.deepEqual(floorsOf('rsc'), ['pnpm-lock.yaml: react-server-dom-webpack@19.2.0']);
  const rule = floors.packages['react-server-dom-webpack'];
  assert.equal(packageViolation(rule, '19.2.9'), null);
  assert.equal(packageViolation(rule, '19.1.10'), null);
  assert.notEqual(packageViolation(rule, '19.1.9'), null);
  assert.notEqual(packageViolation(rule, '18.3.0-canary-1'), null);
  assert.equal(packageViolation(rule, '19.3.0'), null);
});

test('a pre-release pnpm and a pnpm field in package.json fail', () => {
  assert.deepEqual(floorsOf('pnpm-field').sort(), [
    'package.json: packageManager pnpm@12.0.0-alpha.3',
    'package.json: pnpm.overrides',
  ]);
});

test('a scanner ignore file fails', () => {
  assert.deepEqual(floorsOf('ignore-file'), ['.trivyignore: scanner ignore file']);
});

test('a compliant tree passes', () => {
  assert.deepEqual(floorsOf('compliant'), []);
  assert.equal(packageViolation(floors.packages['@playwright/mcp'], '0.0.85'), 'must be exactly 0.0.84');
});

test('an ignored dependency build script fails', () => {
  assert.deepEqual(checkModulesState('{"ignoredBuilds":["esbuild@0.28.2"]}', 'app').map((f) => f.key),
    ['app: build script of esbuild@0.28.2']);
  assert.deepEqual(checkModulesState('ignoredBuilds:\n  - esbuild@0.28.2\nlayoutVersion: 5\n', 'app').length, 1);
  assert.deepEqual(checkModulesState('{"ignoredBuilds":[]}', 'app'), []);
});

test('high and critical advisories fail and lower ones pass', () => {
  assert.deepEqual(auditFindings(fixture('audit/findings.json'), 'web').map((f) => f.key), [
    'web: GHSA-aaaa-bbbb-cccc example-high@1.0.0',
    'web: GHSA-dddd-eeee-ffff example-critical@2.0.0',
    'web: GHSA-dddd-eeee-ffff example-critical@2.1.0',
  ]);
  assert.deepEqual(auditFindings(fixture('audit/clean.json'), 'web'), []);
});

test('an audit that did not reach the registry fails', () => {
  assert.throws(() => auditFindings(fixture('audit/registry-error.json'), 'web'), /no advisories/);
  assert.throws(() => auditFindings('', 'web'), /not JSON/);
});

test('license expressions are read as SPDX', () => {
  const allow = new Set(policy.allow);
  assert.equal(allowed('(MIT OR CC0-1.0)', allow), true);
  assert.equal(allowed('MIT AND ISC', allow), true);
  assert.equal(allowed('MIT AND GPL-3.0-only', allow), false);
  assert.equal(allowed('(GPL-3.0-only OR MIT) AND Apache-2.0', allow), true);
  assert.equal(allowed('SEE LICENSE IN LICENSE.md', allow), false);
  assert.equal(allowed('(MIT', allow), false);
  assert.equal(allowed('', allow), false);
});

test('licenses outside the policy fail with the package name', () => {
  assert.deepEqual(pnpmFindings(fixture('licenses/pnpm.json'), 'web', policy).map((f) => f.key), [
    'web: example-mixed@1.0.0 MIT AND GPL-3.0-only',
    'web: example-gpl@1.0.0 GPL-3.0-only',
    'web: example-gpl@1.1.0 GPL-3.0-only',
    'web: example-unknown@0.1.0 Unknown',
  ]);
  assert.deepEqual(goFindings(fixture('licenses/go.csv'), 'agent', policy).map((f) => f.key), [
    'agent: example.com/nolicense Unknown',
    'agent: example.com/copyleft AGPL-3.0',
  ]);
  assert.throws(() => goFindings('\n', 'agent', policy), /report is empty/);
  assert.throws(() => pnpmFindings('{}', 'web', policy), /list is empty/);
});

test('exceptions need an expiry, lapse on that date and must be removed once unused', () => {
  const findings = [{ key: 'a', message: 'a fails' }, { key: 'b', message: 'b fails' }];
  const entry = (key, expires) => ({ check: 'floors', key, expires, approvedBy: '', until: 'T0.0' });
  let result = applyExceptions('floors', findings, [entry('a', '2030-01-01')], '2029-12-31');
  assert.deepEqual(result.failures, ['b fails']);
  assert.equal(result.excepted.length, 1);
  result = applyExceptions('floors', findings.slice(0, 1), [entry('a', '2029-12-30')], '2029-12-31');
  assert.match(result.failures[0], /expired on 2029-12-30/);
  result = applyExceptions('floors', [], [entry('a', '2030-01-01')], '2029-12-31');
  assert.match(result.failures[0], /matches no finding/);
  assert.equal(isDate('2027-99-99'), false);
  assert.equal(isDate('2027-02-29'), false);
  assert.equal(isDate('2028-02-29'), true);
  assert.equal(applyExceptions('floors', [], [entry('a', '2029-99-99')], '2029-12-31').failures.length, 1);
  result = applyExceptions('floors', [], [{ check: 'floors', key: 'a' }], '2029-12-31');
  assert.match(result.failures[0], /malformed/);
  result = applyExceptions('audit', findings, [entry('a', '2030-01-01')], '2029-12-31');
  assert.equal(result.failures.length, 2, 'an exception applies to its own check only');
});

test('image findings are keyed by image, package and version, once each', () => {
  const report = JSON.stringify({ Results: [
    { Target: 'Node.js', Vulnerabilities: [
      { VulnerabilityID: 'CVE-1', PkgName: 'tar', InstalledVersion: '7.5.22', PkgPath: 'usr/lib/npm/tar/package.json', Severity: 'HIGH', FixedVersion: '8.0.0' },
      { VulnerabilityID: 'CVE-1', PkgName: 'tar', InstalledVersion: '7.5.22', PkgPath: 'usr/lib/other/tar/package.json', Severity: 'HIGH' },
    ] },
    { Target: 'app/main', Vulnerabilities: null },
  ] });
  assert.deepEqual(imageFindings(report, 'dashboard').map((f) => f.key), ['dashboard: CVE-1 tar@7.5.22']);
  assert.deepEqual(imageFindings('{"Results":null}', 'agent'), []);
  assert.throws(() => imageFindings('not json', 'agent'), /not JSON/);
  const entries = [
    { check: 'images', key: 'dashboard: CVE-1 tar@7.5.22' },
    { check: 'images', key: 'agent: CVE-2 x@1' },
    { check: 'audit', key: 'dashboard: GHSA-1 y@1' },
  ];
  assert.deepEqual(imageExceptions(entries, 'dashboard').map((e) => e.key),
    ['dashboard: CVE-1 tar@7.5.22', 'dashboard: GHSA-1 y@1']);
});

test('the command-line checks exit 1 on a finding and 0 on a clean input', () => {
  const dir = mkdtempSync(join(tmpdir(), 'checks-'));
  const empty = join(dir, 'exceptions.json');
  writeFileSync(empty, '{"exceptions":[]}\n');
  const run = (script, args) => {
    try {
      execFileSync(process.execPath, [join(here, script), '--exceptions', empty, ...args], { stdio: 'pipe' });
      return 0;
    } catch (error) {
      return error.status;
    }
  };
  try {
    assert.equal(run('audit.mjs', [`web=${join(testdata, 'audit/findings.json')}`]), 1);
    assert.equal(run('audit.mjs', [`web=${join(testdata, 'audit/clean.json')}`]), 0);
    assert.equal(run('audit.mjs', [`web=${join(testdata, 'audit/registry-error.json')}`]), 2);
    assert.equal(run('licenses.mjs', ['--pnpm', `web=${join(testdata, 'licenses/pnpm.json')}`]), 1);
    const mit = join(dir, 'mit.json');
    writeFileSync(mit, '{"MIT":[{"name":"x","versions":["1.0.0"]}]}');
    assert.equal(run('licenses.mjs', ['--pnpm', `web=${mit}`]), 0);
    const legacy = join(dir, 'legacy');
    cpSync(join(testdata, 'floors', 'legacy-lock'), legacy, { recursive: true });
    restore(legacy);
    assert.equal(run('floors.mjs', ['--root', legacy]), 1);
    const compliant = join(dir, 'compliant');
    cpSync(join(testdata, 'floors', 'compliant'), compliant, { recursive: true });
    restore(compliant);
    assert.equal(run('floors.mjs', ['--root', compliant]), 0);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('every exception in the repository has an owner decision field and expires', () => {
  const { exceptions } = JSON.parse(readFileSync(join(here, 'security-exceptions.json'), 'utf8'));
  for (const entry of exceptions) {
    assert.ok(['floors', 'audit', 'licenses', 'images'].includes(entry.check), JSON.stringify(entry));
    assert.ok(isDate(entry.expires), `${entry.key} has no valid expiry date`);
    assert.ok(Date.parse(entry.expires) - Date.now() <= 90 * 86400000,
      `${entry.key} expires more than 90 days ahead`);
    if (entry.check === 'images') {
      assert.match(entry.key, /^(agent|dashboard): /, `${entry.key} names no image`);
    }
    assert.equal(typeof entry.approvedBy, 'string');
    assert.ok(entry.until, `${entry.key} names no change that removes it`);
  }
});
