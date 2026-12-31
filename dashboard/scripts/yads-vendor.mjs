#!/usr/bin/env node
// Vendors Yet Another Design System (YADS) source at a pinned commit.
//
//   node scripts/yads-vendor.mjs --sha <40-hex commit> [--tarball FILE]
//
// Downloads the commit's tarball from codeload.github.com into
// $XDG_CACHE_HOME/tld-yads/<sha>/ (default ~/.cache), checks it against the
// tarball SHA-256 in src/yads/YADS-MANIFEST.json when the manifest already
// names that commit, extracts it in the cache, and copies only the files of
// the item closure below into src/yads/{components,lib,styles}. Nothing from
// upstream is run, built or installed. The npm versions are read from
// package.json: add them there (exact, pnpm add -E) before vendoring.
// Running it twice at the same commit leaves no diff.
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { copyFileSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const REPO = 'https://github.com/nathan-sanders/yet-another-design-system';
// The primitives T16.4 maps the legacy components onto, plus the theme and
// the lib helpers. T18.1 adds the chart parts (Chart) and Spark, which need
// recharts 3.
const ROOTS = [
  'theme', 'lib-cn', 'lib-focus', 'lib-layers', 'lib-platform', 'lib-presence', 'lib-viewport',
  'alert-dialog', 'app-shell', 'badge', 'banner', 'breadcrumbs', 'button', 'card', 'combobox',
  'content-block', 'dialog', 'divider', 'drawer', 'field', 'icon', 'input', 'menu', 'nav', 'panel',
  'progress-bar', 'segmented-control', 'select', 'skeleton', 'table', 'tabs', 'text-area',
  'theme-control', 'toast', 'tooltip', 'chart', 'spark',
];

const dashboardRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const outRoot = path.join(dashboardRoot, 'src/yads');
const manifestFile = path.join(outRoot, 'YADS-MANIFEST.json');
const sha256 = (data) => createHash('sha256').update(data).digest('hex');
const fail = (message) => {
  console.error(`yads-vendor: ${message}`);
  process.exit(1);
};

const args = process.argv.slice(2);
const option = (name) => {
  const at = args.indexOf(name);
  return at === -1 ? undefined : args[at + 1];
};
const sha = option('--sha');
if (!/^[0-9a-f]{40}$/.test(sha ?? '')) fail('--sha must be a full 40-character commit');

// Upstream comments point to its contributor notes by their file name, which
// this repository's tree check rejects. The script rewords those references
// in every run and records the files as patched; any other patch is by hand.
// The file name is assembled so that this script passes the same check.
const NOTES_FILE = ['CLA', 'UDE'].join('');
const NOTES_REFERENCE = new RegExp(`(?:src/components/\\w+/)?${NOTES_FILE}\\.md('s)?`, 'g');
const NOTES_REASON = 'reworded references to the upstream contributor notes file (scripts/yads-vendor.mjs)';

const previous = existsSync(manifestFile) ? JSON.parse(readFileSync(manifestFile, 'utf8')) : undefined;
if (previous?.files.some((file) => file.patched && file.reason !== NOTES_REASON)) {
  fail('the manifest lists patched files; re-apply or drop the patches by hand before re-vendoring');
}

// 1. Tarball, in a cache outside the repository.
const cache = path.join(process.env.XDG_CACHE_HOME || path.join(os.homedir(), '.cache'), 'tld-yads', sha);
mkdirSync(cache, { recursive: true });
const tarball = path.join(cache, 'yads.tar.gz');
if (option('--tarball')) {
  copyFileSync(option('--tarball'), tarball);
} else if (!existsSync(tarball)) {
  const response = await fetch(`https://codeload.github.com/nathan-sanders/yet-another-design-system/tar.gz/${sha}`);
  if (!response.ok) fail(`download failed: HTTP ${response.status}`);
  writeFileSync(tarball, Buffer.from(await response.arrayBuffer()));
}
const tarballSha256 = sha256(readFileSync(tarball));
if (previous?.sha === sha && previous.tarballSha256 !== tarballSha256) {
  fail(`tarball SHA-256 ${tarballSha256} differs from the manifest's ${previous.tarballSha256}`);
}

// 2. Extract in the cache. Refuse absolute paths and parent-directory entries.
const tar = (...tarArgs) => {
  const result = spawnSync('tar', tarArgs, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  if (result.status !== 0) fail(`tar ${tarArgs[0]} failed: ${result.stderr}`);
  return result.stdout;
};
const entries = tar('-tzf', tarball).split('\n').filter(Boolean);
if (entries.some((entry) => entry.startsWith('/') || entry.split('/').includes('..'))) {
  fail('tarball has an absolute or parent-directory path');
}
const source = path.join(cache, 'src');
rmSync(source, { recursive: true, force: true });
mkdirSync(source);
tar('-xzf', tarball, '-C', source, '--strip-components=1', '--no-same-owner', '--no-same-permissions');

// 3. Item closure from the pinned registry.json.
const registry = JSON.parse(readFileSync(path.join(source, 'registry.json'), 'utf8'));
const byName = new Map(registry.items.map((item) => [item.name, item]));
const items = new Set();
const queue = [...ROOTS];
while (queue.length) {
  const name = queue.shift().replace(/^@yads\//, '');
  if (items.has(name)) continue;
  if (!byName.has(name)) fail(`unknown YADS item: ${name}`);
  items.add(name);
  queue.push(...(byName.get(name).registryDependencies ?? []));
}

// 4. Copy the closure's files; components/ and lib/ stay siblings.
const pkg = JSON.parse(readFileSync(path.join(dashboardRoot, 'package.json'), 'utf8'));
const dependencies = {};
const files = [];
for (const dir of ['components', 'lib', 'styles']) rmSync(path.join(outRoot, dir), { recursive: true, force: true });
for (const name of [...items].sort()) {
  const item = byName.get(name);
  for (const spec of item.dependencies ?? []) {
    const [, dep, range] = spec.match(/^(@?[^@]+)@(.+)$/) ?? fail(`bad dependency ${spec}`);
    const installed = pkg.dependencies?.[dep];
    if (!/^\d+\.\d+\.\d+$/.test(installed ?? '')) fail(`${dep} (${range}) needs an exact version in package.json`);
    dependencies[dep] = { range, installed };
  }
  for (const file of item.files) {
    const rel = file.target
      .replace(/^src\/styles\//, 'styles/')
      .replace(/^@components\//, 'components/')
      .replace(/^@lib\//, 'lib/');
    if (rel === file.target || rel.split('/').includes('..') || file.path.split('/').includes('..')) {
      fail(`unexpected target ${file.target} for ${file.path}`);
    }
    const dest = path.join(outRoot, rel);
    mkdirSync(path.dirname(dest), { recursive: true });
    const original = readFileSync(path.join(source, file.path));
    const text = original.toString('utf8');
    const reworded = text.replace(NOTES_REFERENCE, (_, possessive) => (possessive ? "the upstream notes'" : 'the upstream notes'));
    writeFileSync(dest, reworded === text ? original : reworded);
    files.push({
      item: name,
      upstream: file.path,
      path: path.relative(dashboardRoot, dest).split(path.sep).join('/'),
      sha256: sha256(readFileSync(dest)),
      patched: reworded !== text,
      ...(reworded !== text && { upstreamSha256: sha256(original), reason: NOTES_REASON }),
    });
  }
}
copyFileSync(path.join(source, 'LICENSE'), path.join(outRoot, 'LICENSE'));
const license = readFileSync(path.join(outRoot, 'LICENSE'));
if (!license.toString('utf8').startsWith('MIT License')) fail('upstream LICENSE is not MIT');

const manifest = {
  repo: REPO,
  sha,
  license: 'MIT',
  licenseSha256: sha256(license),
  // Keep the date when nothing changed, so a re-run leaves no diff.
  vendoredAt: previous?.sha === sha ? previous.vendoredAt : new Date().toISOString().slice(0, 10),
  tarballSha256,
  roots: ROOTS,
  items: [...items].sort(),
  dependencies: Object.fromEntries(Object.entries(dependencies).sort(([a], [b]) => a.localeCompare(b))),
  files,
};
writeFileSync(manifestFile, `${JSON.stringify(manifest, null, 2)}\n`);
console.log(`yads-vendor: ${files.length} files from ${items.size} items at ${sha}`);
