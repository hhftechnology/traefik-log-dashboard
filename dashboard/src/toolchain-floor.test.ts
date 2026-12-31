// @vitest-environment node
//
// Security floors for the dashboard toolchain. The floors come from the
// project's security floor register: no dashboard tool may resolve below
// them. The versions are read from the installed packages, so the test
// fails as soon as the lockfile resolves anything older.
import { createRequire } from 'node:module';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const dashboardRoot = path.resolve(__dirname, '..');
const requireFromDashboard = createRequire(path.join(dashboardRoot, 'package.json'));

// Finds the manifest of a package as Node would resolve it from `from`.
// Some packages do not export ./package.json, so walk the module search
// paths instead of resolving the file itself.
function manifestPath(name: string, from: NodeRequire): string {
  for (const dir of from.resolve.paths(name) ?? []) {
    const candidate = path.join(dir, name, 'package.json');
    try {
      readFileSync(candidate);
      return candidate;
    } catch {
      // Not installed in this folder; keep looking.
    }
  }
  throw new Error(`${name} is not installed`);
}

function installedVersion(name: string, from = requireFromDashboard): string {
  return JSON.parse(readFileSync(manifestPath(name, from), 'utf8')).version as string;
}

function compare(a: string, b: string): number {
  const parse = (v: string) => {
    const [core, pre] = v.split('-', 2);
    return { nums: core.split('.').map(Number), pre };
  };
  const x = parse(a);
  const y = parse(b);
  for (let i = 0; i < 3; i += 1) {
    const diff = (x.nums[i] ?? 0) - (y.nums[i] ?? 0);
    if (diff !== 0) return diff;
  }
  // A prerelease sorts below its release.
  if (x.pre && !y.pre) return -1;
  if (!x.pre && y.pre) return 1;
  return 0;
}

const floors: Array<[name: string, floor: string]> = [
  ['vite', '8.4.3'],
  ['@vitejs/plugin-react', '6.3.1'],
];

describe('dashboard toolchain floors', () => {
  it.each(floors)('%s is at or above %s', (name, floor) => {
    const version = installedVersion(name);
    expect(version.includes('-'), `${name} ${version} is a prerelease`).toBe(false);
    expect(compare(version, floor), `${name} ${version} is below ${floor}`).toBeGreaterThanOrEqual(0);
  });

  // Vite 8 bundles with Rolldown and loads esbuild only when a config asks
  // for it, and launch-editor only through its dev server. When either is
  // installed beside vite it must meet its floor.
  it.each([
    ['esbuild', '0.28.1'],
    ['launch-editor', '2.14.2'],
  ])('%s resolved from vite is at or above %s, if installed', (name, floor) => {
    const viteRequire = createRequire(manifestPath('vite', requireFromDashboard));
    let version: string;
    try {
      version = installedVersion(name, viteRequire);
    } catch {
      return;
    }
    expect(compare(version, floor), `${name} ${version} is below ${floor}`).toBeGreaterThanOrEqual(0);
  });

  it('react and react-dom are the same exact stable 19.x release', () => {
    const react = installedVersion('react');
    const reactDom = installedVersion('react-dom');
    expect(reactDom).toBe(react);
    expect(react).toMatch(/^19\.\d+\.\d+$/);
  });

  it('package.json pins exact versions for the toolchain', () => {
    const manifest = JSON.parse(readFileSync(path.join(dashboardRoot, 'package.json'), 'utf8'));
    const all = { ...manifest.dependencies, ...manifest.devDependencies } as Record<string, string>;
    for (const name of ['vite', '@vitejs/plugin-react', 'react', 'react-dom', 'typescript']) {
      expect(all[name], `${name} must be pinned to an exact version`).toMatch(/^\d+\.\d+\.\d+$/);
    }
  });
});
