#!/usr/bin/env node
// Checks vendored YADS source against src/yads/YADS-MANIFEST.json without
// downloading anything: every listed file still has its recorded SHA-256
// (a patched file needs `patched: true` and a reason), no unlisted file sits
// under src/yads, the LICENSE is unchanged, every manifest dependency is
// pinned to the same exact version in package.json, and every package a
// vendored file imports is a dependency of the dashboard.
//
//   node scripts/yads-verify.mjs
import { createHash } from 'node:crypto';
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const dashboardRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const yadsRoot = path.join(dashboardRoot, 'src/yads');
const OWN_FILES = ['YADS-MANIFEST.json', 'LICENSE', 'yads-manifest.test.ts'].map((name) => `src/yads/${name}`);
const sha256 = (file) => createHash('sha256').update(readFileSync(file)).digest('hex');
const relative = (file) => path.relative(dashboardRoot, file).split(path.sep).join('/');

const manifest = JSON.parse(readFileSync(path.join(yadsRoot, 'YADS-MANIFEST.json'), 'utf8'));
const pkg = JSON.parse(readFileSync(path.join(dashboardRoot, 'package.json'), 'utf8'));
const errors = [];

if (sha256(path.join(yadsRoot, 'LICENSE')) !== manifest.licenseSha256) errors.push('LICENSE differs from the manifest');

const listed = new Set(OWN_FILES);
for (const file of manifest.files) {
  listed.add(file.path);
  let actual;
  try {
    actual = sha256(path.join(dashboardRoot, file.path));
  } catch {
    errors.push(`${file.path} is missing`);
    continue;
  }
  if (actual !== file.sha256) errors.push(`${file.path} changed (sha256 ${actual})`);
  if (file.patched && !file.reason) errors.push(`${file.path} is patched without a reason`);
}

const onDisk = readdirSync(yadsRoot, { withFileTypes: true, recursive: true })
  .filter((entry) => entry.isFile())
  .map((entry) => relative(path.join(entry.parentPath, entry.name)));
for (const file of onDisk) if (!listed.has(file)) errors.push(`${file} is not in the manifest`);

for (const [name, { installed }] of Object.entries(manifest.dependencies)) {
  if (pkg.dependencies?.[name] !== installed) {
    errors.push(`${name} is ${installed} in the manifest but ${pkg.dependencies?.[name] ?? 'missing'} in package.json`);
  }
}

// Bare imports of vendored files: react and react-dom come with the app.
const known = new Set(['react', 'react-dom', ...Object.keys(pkg.dependencies ?? {})]);
const importPattern = /\bfrom\s+['"]([^'"./][^'"]*)['"]/g;
for (const file of manifest.files) {
  const text = readFileSync(path.join(dashboardRoot, file.path), 'utf8');
  for (const [, specifier] of text.matchAll(importPattern)) {
    const name = specifier.startsWith('@') ? specifier.split('/').slice(0, 2).join('/') : specifier.split('/')[0];
    if (!known.has(name)) errors.push(`${file.path} imports ${name}, which is not a dashboard dependency`);
  }
}

if (errors.length) {
  for (const error of errors) console.error(`yads-verify: ${error}`);
  process.exit(1);
}
console.log(`yads-verify: ${manifest.files.length} files match ${manifest.sha}`);
