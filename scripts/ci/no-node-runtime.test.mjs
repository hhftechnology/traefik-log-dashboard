// The dashboard runs on the Go server only (v4). This test fails when the
// retired Node runtime comes back: the Express server sources or their
// built output, the server's own runtime manifests and scripts, a Node
// server dependency in a lock file, a Dockerfile whose final stage is a
// Node image, or a compiled program committed to the repository.
// Built-ins only.
//
//   node --test scripts/ci/no-node-runtime.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..', '..');
const git = (...args) => execFileSync('git', ['-C', root, ...args], { encoding: 'utf8', maxBuffer: 64 << 20 });
const tracked = git('ls-files', '-z').split('\0').filter(Boolean);

// Paths that only the Node server used.
const retiredPaths = [
  /^dashboard\/server\//,
  /^dashboard\/dist-server\//,
  /^dashboard\/runtime\//,
  /(^|\/)package\.runtime\.json$/,
  /^dashboard\/docker-entrypoint\.sh$/,
  /^dashboard\/nginx\.conf\.template$/,
  /^dashboard\/tsconfig\.server\.json$/,
];

// Packages only the Node server needed.
const serverPackages = ['express', 'better-sqlite3', 'http-proxy-middleware', 'maxmind'];

test('no tracked file belongs to the Node server', () => {
  const found = tracked.filter((path) => retiredPaths.some((re) => re.test(path)));
  assert.deepEqual(found, []);
});

test('the dashboard package has no server scripts or server dependencies', () => {
  const pkg = JSON.parse(readFileSync(join(root, 'dashboard', 'package.json'), 'utf8'));
  const scripts = Object.keys(pkg.scripts ?? {}).filter((name) => ['build:server', 'start', 'type-check:server'].includes(name));
  assert.deepEqual(scripts, [], 'server scripts in dashboard/package.json');
  const deps = { ...pkg.dependencies, ...pkg.devDependencies, ...pkg.optionalDependencies };
  const found = Object.keys(deps).filter((name) => serverPackages.includes(name.replace(/^@types\//, '')));
  assert.deepEqual(found, [], 'server packages in dashboard/package.json');
  assert.ok(!(pkg.files ?? []).includes('dist-server'), 'dist-server in the files list');
});

test('no lock file resolves a Node server package', () => {
  const locks = tracked.filter((path) => /(^|\/)(pnpm-lock\.yaml|package-lock\.json|yarn\.lock|npm-shrinkwrap\.json)$/.test(path));
  const found = [];
  for (const lock of locks) {
    const text = readFileSync(join(root, lock), 'utf8');
    for (const name of serverPackages) {
      // pnpm keys read "  express@4.22.1:" or "/express@4.22.1"; npm keys
      // read "node_modules/express".
      const escaped = name.replace(/[-/]/g, '\\$&');
      const re = new RegExp(`(^|[\\s/'"])${escaped}@\\d|node_modules/${escaped}["/]`, 'm');
      if (re.test(text)) found.push(`${lock}: ${name}`);
    }
  }
  assert.deepEqual(found, []);
});

test('no Dockerfile ends in a Node stage', () => {
  const dockerfiles = tracked.filter((path) => /(^|\/)Dockerfile[^/]*$/.test(path));
  const found = [];
  for (const file of dockerfiles) {
    const froms = readFileSync(join(root, file), 'utf8')
      .split('\n')
      .filter((line) => /^\s*FROM\s/i.test(line));
    const last = froms.at(-1) ?? '';
    const image = last.replace(/^\s*FROM\s+(--\S+\s+)*/i, '').split(/\s+/)[0];
    if (/^(docker\.io\/)?(library\/)?node(:|@|$)/i.test(image)) found.push(`${file}: ${last.trim()}`);
  }
  assert.deepEqual(found, []);
});

test('no compiled program is tracked', () => {
  // Any tracked file that starts with the ELF magic number, whatever its
  // mode (a binary committed as 100755 or as 100644).
  const found = [];
  for (const path of tracked) {
    let head;
    try {
      head = readFileSync(join(root, path)).subarray(0, 4);
    } catch {
      continue;
    }
    if (head.length === 4 && head[0] === 0x7f && head.toString('latin1', 1, 4) === 'ELF') found.push(path);
  }
  assert.deepEqual(found, []);
});
