// @vitest-environment node
//
// The vendored YADS source must match YADS-MANIFEST.json exactly: the pinned
// repository and commit, the MIT license, the item list, every file's
// SHA-256 and the exact npm versions the vendored items need. Anything under
// src/yads that the manifest does not list fails the test, so a file cannot
// be added or edited by hand without the manifest saying so.
import { createHash } from 'node:crypto';
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

interface ManifestFile {
  item: string;
  upstream: string;
  path: string;
  sha256: string;
  patched: boolean;
  reason?: string;
}

interface Manifest {
  repo: string;
  sha: string;
  license: string;
  licenseSha256: string;
  vendoredAt: string;
  tarballSha256: string;
  roots: string[];
  items: string[];
  dependencies: Record<string, { range: string; installed: string }>;
  files: ManifestFile[];
}

const yadsRoot = __dirname;
const dashboardRoot = path.resolve(yadsRoot, '../..');
// Files in src/yads that are the app's own, not vendored.
const OWN_FILES = ['YADS-MANIFEST.json', 'LICENSE', 'yads-manifest.test.ts'];

const sha256 = (file: string) => createHash('sha256').update(readFileSync(file)).digest('hex');

function listFiles(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true, recursive: true })
    .filter((entry) => entry.isFile())
    .map((entry) => path.relative(dashboardRoot, path.join(entry.parentPath, entry.name)).split(path.sep).join('/'));
}

function readManifest(): Manifest {
  return JSON.parse(readFileSync(path.join(yadsRoot, 'YADS-MANIFEST.json'), 'utf8')) as Manifest;
}

describe('vendored YADS', () => {
  it('names the pinned repository, commit, license and date', () => {
    const manifest = readManifest();
    expect(manifest.repo).toBe('https://github.com/nathan-sanders/yet-another-design-system');
    expect(manifest.sha).toMatch(/^[0-9a-f]{40}$/);
    expect(manifest.tarballSha256).toMatch(/^[0-9a-f]{64}$/);
    expect(manifest.license).toBe('MIT');
    expect(manifest.vendoredAt).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    const license = readFileSync(path.join(yadsRoot, 'LICENSE'), 'utf8');
    expect(license.startsWith('MIT License')).toBe(true);
    expect(sha256(path.join(yadsRoot, 'LICENSE'))).toBe(manifest.licenseSha256);
  });

  it('includes the theme and every root item, and chart items only on recharts 3', () => {
    const { items, roots, dependencies } = readManifest();
    expect(items).toContain('theme');
    for (const root of roots) expect(items).toContain(root);
    expect(items).toEqual([...items].sort());
    // T18.1 brought the chart parts and Spark; YADS charts need recharts ^3.10.1.
    if (items.some((item) => item === 'chart' || item === 'spark' || item.endsWith('-series'))) {
      expect(dependencies.recharts?.installed).toMatch(/^3\.\d+\.\d+$/);
    }
  });

  it('matches every file hash and lists every file under src/yads', () => {
    const { files } = readManifest();
    for (const file of files) {
      if (file.patched) expect(file.reason, `${file.path} is patched without a reason`).toBeTruthy();
      expect(sha256(path.join(dashboardRoot, file.path)), file.path).toBe(file.sha256);
    }
    const listed = new Set([...files.map((file) => file.path), ...OWN_FILES.map((name) => `src/yads/${name}`)]);
    expect(listFiles(yadsRoot).filter((file) => !listed.has(file))).toEqual([]);
  });

  it('pins every npm dependency to the exact version in package.json', () => {
    const { dependencies } = readManifest();
    const pkg = JSON.parse(readFileSync(path.join(dashboardRoot, 'package.json'), 'utf8')) as {
      dependencies: Record<string, string>;
    };
    expect(Object.keys(dependencies).length).toBeGreaterThan(0);
    for (const [name, { installed }] of Object.entries(dependencies)) {
      expect(installed, name).toMatch(/^\d+\.\d+\.\d+$/);
      expect(pkg.dependencies[name], name).toBe(installed);
    }
  });
});
