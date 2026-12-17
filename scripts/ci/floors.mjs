#!/usr/bin/env node
// Checks the repository against the security floors in scripts/ci/floors.json.
// Built-ins only; every file is read line by line.
//
//   node scripts/ci/floors.mjs [--root DIR] [--floors FILE] [--exceptions FILE]
//                              [--installed DIR]...
//
// It fails when:
//   - a go.mod declares a go or toolchain version below the Go floor,
//   - a Dockerfile FROM image is not pinned by digest (scratch and earlier
//     stages excepted), or a golang builder tag is below the Go floor,
//   - a package.json next to a pnpm-lock.yaml does not pin a stable pnpm of
//     the required major, or any package.json carries a "pnpm" field with
//     overrides or build approvals (pnpm reads those from pnpm-workspace.yaml),
//   - a pnpm-lock.yaml resolves a package below its floor,
//   - a scanner ignore file is present (exceptions live in
//     scripts/ci/security-exceptions.json, with an owner and an expiry date),
//   - with --installed, pnpm recorded an ignored dependency build script in
//     that directory's node_modules.
// Directories named node_modules or testdata, and dot directories, are skipped.
import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { dirname, join, relative, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { applyExceptions, loadExceptions, report, today } from './exceptions.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const IGNORE_FILES = new Set(['.trivyignore', '.trivyignore.yaml', '.gitleaksignore', '.gitleaks.toml']);
const PNPM_FIELD_KEYS = ['overrides', 'onlyBuiltDependencies', 'neverBuiltDependencies',
  'ignoredBuiltDependencies', 'allowBuilds', 'allowedDeprecatedVersions', 'patchedDependencies'];

// Compares dotted versions; a pre-release sorts below its release.
export function compareVersions(a, b) {
  const split = (v) => {
    const [core, pre = ''] = String(v).split('+')[0].split('-', 2);
    return { parts: core.split('.').map((n) => Number.parseInt(n, 10) || 0), pre };
  };
  const x = split(a);
  const y = split(b);
  for (let i = 0; i < Math.max(x.parts.length, y.parts.length); i += 1) {
    const d = (x.parts[i] ?? 0) - (y.parts[i] ?? 0);
    if (d !== 0) return Math.sign(d);
  }
  if (x.pre === y.pre) return 0;
  if (!x.pre) return 1;
  if (!y.pre) return -1;
  return x.pre < y.pre ? -1 : 1;
}

const below = (version, floor) => compareVersions(version, floor) < 0;

// Returns the reason a package version breaks its floor, or null.
export function packageViolation(rule, version) {
  if (rule.exact !== undefined) {
    return version === rule.exact ? null : `must be exactly ${rule.exact}`;
  }
  if (rule.lines) {
    const line = version.split('.').slice(0, 2).join('.');
    if (rule.lines[line] !== undefined) {
      return below(version, rule.lines[line]) ? `is below ${rule.lines[line]}` : null;
    }
  }
  if (rule.minimum !== undefined && below(version, rule.minimum)) {
    return `is below ${rule.minimum}`;
  }
  return null;
}

const finding = (file, subject, reason) => ({
  key: `${file}: ${subject}`,
  message: `${file}: ${subject} ${reason}`,
});

export function checkGoMod(text, file, floors) {
  const found = [];
  for (const line of text.split('\n')) {
    const m = /^(go|toolchain)\s+(?:go)?([0-9][0-9A-Za-z.-]*)\s*$/.exec(line.trim());
    if (m && below(m[2], floors.go.minimum)) {
      found.push(finding(file, `${m[1]} ${m[2]}`, `is below ${floors.go.minimum}`));
    }
  }
  return found;
}

export function checkDockerfile(text, file, floors) {
  const found = [];
  const stages = [];
  for (const raw of text.split('\n')) {
    const words = raw.trim().split(/\s+/);
    if (words[0]?.toUpperCase() !== 'FROM') continue;
    const args = words.slice(1).filter((w) => !w.startsWith('--'));
    const image = args[0];
    if (!image) continue;
    const earlier = [...stages];
    if (args[1]?.toUpperCase() === 'AS' && args[2]) stages.push(args[2].toLowerCase());
    if (image === 'scratch' || earlier.includes(image.toLowerCase())) continue;
    if (image.includes('$')) {
      const prefix = image.slice(0, image.indexOf('$')).toLowerCase();
      if (!prefix || !earlier.some((s) => s.startsWith(prefix))) {
        found.push(finding(file, `FROM ${image}`, 'names its image through a variable'));
      }
      continue;
    }
    if (!/@sha256:[0-9a-f]{64}$/.test(image)) {
      found.push(finding(file, `FROM ${image}`, 'is not pinned by digest'));
    }
    const ref = image.split('@')[0];
    const colon = ref.lastIndexOf(':');
    const repo = colon > ref.lastIndexOf('/') ? ref.slice(0, colon) : ref;
    const tag = colon > ref.lastIndexOf('/') ? ref.slice(colon + 1) : '';
    const name = repo.replace(/^(docker\.io\/)?(library\/)?/, '');
    const rule = floors.images[name];
    if (rule) {
      const version = /^([0-9]+(?:\.[0-9]+)*)/.exec(tag)?.[1];
      if (!version || below(version, rule.minimum)) {
        found.push(finding(file, `FROM ${ref}`, `is below ${rule.minimum}`));
      }
    }
  }
  return found;
}

export function checkPackageJson(text, file, floors, hasLock) {
  const found = [];
  const pkg = JSON.parse(text);
  const pm = floors.packageManager;
  if (hasLock || pkg.packageManager !== undefined) {
    const m = /^([^@]+)@([0-9][^+]*)/.exec(pkg.packageManager ?? '');
    const version = m?.[2] ?? '';
    if (!m || m[1] !== pm.name || version.includes('-')
        || Number.parseInt(version, 10) !== pm.major || below(version, pm.minimum)) {
      found.push(finding(file, `packageManager ${pkg.packageManager ?? '(missing)'}`,
        `must be a stable ${pm.name} ${pm.major}.x at or above ${pm.minimum}`));
    }
  }
  if (pkg.pnpm && typeof pkg.pnpm === 'object') {
    for (const key of PNPM_FIELD_KEYS.filter((k) => k in pkg.pnpm)) {
      found.push(finding(file, `pnpm.${key}`, 'belongs in pnpm-workspace.yaml'));
    }
  }
  return found;
}

// Reads the keys of the top-level packages: block of a pnpm v9 lockfile.
export function lockPackages(text) {
  const packages = [];
  let inside = false;
  for (const line of text.split('\n')) {
    if (/^\S/.test(line)) {
      inside = line.trimEnd() === 'packages:';
      continue;
    }
    if (!inside) continue;
    const m = /^ {2}'?((?:@[^/@\s']+\/)?[^@\s'/]+)@([^(':\s]+)/.exec(line);
    if (m) packages.push({ name: m[1], version: m[2] });
  }
  return packages;
}

export function checkLock(text, file, floors) {
  const found = [];
  for (const { name, version } of lockPackages(text)) {
    const rule = floors.packages[name];
    const reason = rule && packageViolation(rule, version);
    if (reason) found.push(finding(file, `${name}@${version}`, reason));
  }
  return found;
}

// node_modules/.modules.yaml as pnpm writes it (JSON in pnpm 12, YAML before).
export function checkModulesState(text, label) {
  let ignored = [];
  try {
    ignored = JSON.parse(text).ignoredBuilds ?? [];
  } catch {
    const lines = text.split('\n');
    const start = lines.findIndex((l) => /^ignoredBuilds:/.test(l));
    if (start !== -1) {
      for (const line of lines.slice(start + 1)) {
        const m = /^\s+-\s+['"]?([^'"]+)['"]?\s*$/.exec(line);
        if (!m) break;
        ignored.push(m[1]);
      }
    }
  }
  return ignored.map((name) => finding(label, `build script of ${name}`, 'was ignored: approve or refuse it in pnpm-workspace.yaml'));
}

function* walk(root, dir = root) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name.startsWith('.') || entry.name === 'node_modules' || entry.name === 'testdata') continue;
      yield* walk(root, path);
    } else {
      yield relative(root, path).split(sep).join('/');
    }
  }
}

export function checkTree(root, floors) {
  const found = [];
  const files = [...walk(root)];
  for (const file of files) {
    const base = file.split('/').pop();
    const read = () => readFileSync(join(root, file), 'utf8');
    if (IGNORE_FILES.has(base)) {
      found.push(finding(file, 'scanner ignore file', 'is not allowed; use scripts/ci/security-exceptions.json'));
    } else if (base === 'go.mod') {
      found.push(...checkGoMod(read(), file, floors));
    } else if (base === 'Dockerfile' || base.endsWith('.Dockerfile') || base.startsWith('Dockerfile.')) {
      found.push(...checkDockerfile(read(), file, floors));
    } else if (base === 'package.json') {
      const lock = join(root, dirname(file), 'pnpm-lock.yaml');
      found.push(...checkPackageJson(read(), file, floors, existsSync(lock)));
    } else if (base === 'pnpm-lock.yaml') {
      found.push(...checkLock(read(), file, floors));
    }
  }
  return found;
}

function main(argv) {
  let root = process.cwd();
  let floorsPath = join(here, 'floors.json');
  let exceptionsPath = join(here, 'security-exceptions.json');
  const installed = [];
  for (let i = 0; i < argv.length; i += 1) {
    const value = argv[i + 1];
    if (argv[i] === '--root') root = value;
    else if (argv[i] === '--floors') floorsPath = value;
    else if (argv[i] === '--exceptions') exceptionsPath = value;
    else if (argv[i] === '--installed') installed.push(value);
    else throw new Error(`unknown argument: ${argv[i]}`);
    i += 1;
  }
  const floors = JSON.parse(readFileSync(floorsPath, 'utf8'));
  const found = checkTree(root, floors);
  for (const dir of installed) {
    const state = join(dir, 'node_modules', '.modules.yaml');
    if (!existsSync(state)) {
      found.push(finding(dir, 'node_modules', 'is missing: install before checking build scripts'));
    } else {
      found.push(...checkModulesState(readFileSync(state, 'utf8'), dir));
    }
  }
  const exceptions = existsSync(exceptionsPath) ? loadExceptions(exceptionsPath) : [];
  return report('floors', applyExceptions('floors', found, exceptions, today()));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    process.exitCode = main(process.argv.slice(2));
  } catch (error) {
    console.error(`floors: ${error.message}`);
    process.exitCode = 2;
  }
}
