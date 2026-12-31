// Checks that renovate.json covers every dependency source in the tree.
// Built-ins only; the files are read line by line.
//
//   node --test scripts/ci/renovate-scope.test.mjs
//
// It lists each go.mod, each pnpm project (package.json with a
// pnpm-lock.yaml), each Dockerfile FROM, every image field in Compose,
// Kubernetes manifests and the Helm chart, every uses: line in the workflows,
// every Python requirements file and every traefik: image reference. Each
// source must be read by a Renovate manager that has a group rule, or be
// listed in IGNORED below with the reason. It also checks the update policy:
// pull requests into dev-dashboard only, one open at a time except a new
// Traefik release, chore(deps) titles, no automatic merge, our own images
// ignored, approval for majors and toolchains, and Node held on 24.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..', '..');
const read = (path) => readFileSync(join(root, path), 'utf8');
const CONFIG = 'renovate.json';

// Our own images get their versions from the release pipeline.
const OWN_IMAGES = ['hhftechnology/traefik-log-dashboard', 'hhftechnology/traefik-log-dashboard-agent'];

// Sources that Renovate does not update, each with the reason. A key is
// "<kind> <file> <dependency>"; a * in the file matches any characters and a
// dependency of * matches any dependency.
const IGNORED = {
  'download dashboard/Dockerfile pnpm':
    'pnpm release binaries are added with a checksum; they change with packageManager in a toolchain packet',
  'version .github/workflows/* *':
    'toolchain and tool versions in workflow env; raised by hand together with SECURITY-FLOORS',
  'version scripts/ci/install-helm.sh *':
    'helm is built from a tag checked against its commit; raised by hand together with SECURITY-FLOORS',
};

// Default file patterns of the Renovate managers this repository relies on.
// kubernetes has no default; renovate.json sets it.
const DEFAULT_PATTERNS = {
  gomod: ['/(^|/)go\\.mod$/'],
  npm: ['/(^|/)package\\.json$/'],
  dockerfile: ['/(^|/|\\.)([Dd]ocker|[Cc]ontainer)file$/', '/(^|/)([Dd]ocker|[Cc]ontainer)file[^/]*$/'],
  'docker-compose': ['/(^|/)(?:docker-)?compose[^/]*\\.ya?ml$/'],
  'helm-values': ['/(^|/)values\\.ya?ml$/'],
  'github-actions': ['/(^|/)(workflow-templates|\\.(?:github|gitea|forgejo)/(?:workflows|actions))/.+\\.ya?ml$/'],
  pip_requirements: ['/(^|/)[\\w-]*requirements([-._]\\w+)?\\.(txt|pip)$/'],
};

const toRegExp = (pattern) => {
  assert.match(pattern, /^\/.+\/$/, `file pattern ${pattern} must be a /regex/`);
  return new RegExp(pattern.slice(1, -1));
};

const files = execFileSync('git', ['ls-files', '-z'], { cwd: root, encoding: 'utf8' })
  .split('\0')
  .filter((f) => f && existsSync(join(root, f)));

function loadConfig() {
  assert.ok(existsSync(join(root, CONFIG)), `${CONFIG} is missing`);
  return JSON.parse(read(CONFIG));
}

function managerPatterns(config, manager) {
  const own = config[manager]?.managerFilePatterns ?? [];
  return [...(DEFAULT_PATTERNS[manager] ?? []), ...own].map(toRegExp);
}

const reads = (config, manager, file) => managerPatterns(config, manager).some((re) => re.test(file));

const imageName = (ref) => {
  const noDigest = ref.split('@')[0];
  const slash = noDigest.lastIndexOf('/');
  const colon = noDigest.lastIndexOf(':');
  return colon > slash ? noDigest.slice(0, colon) : noDigest;
};

const TEXT_FILE = /\.(ya?ml|mod|txt|json|sh|mjs|ts|tsx|js|md|go)$|(^|\/)Dockerfile[^/]*$/;

// Every dependency source in the tree.
function sources() {
  const out = [];
  const add = (kind, file, dep, line, extra = {}) => out.push({ kind, file, dep, line, ...extra });
  for (const file of files) {
    const base = file.split('/').pop();
    const lines = TEXT_FILE.test(file) ? read(file).split('\n') : [];
    if (base === 'go.mod') add('gomod', file, 'go.mod', 0);
    if (base === 'pnpm-lock.yaml') add('pnpm', file.replace(/pnpm-lock\.yaml$/, 'package.json'), 'pnpm-lock.yaml', 0);
    if (/^Dockerfile/.test(base)) {
      const stages = new Set();
      lines.forEach((text, i) => {
        const from = text.match(/^FROM\s+(?:--platform=\S+\s+)?(\S+)(?:\s+AS\s+(\S+))?/i);
        if (from) {
          const ref = from[1];
          if (ref !== 'scratch' && !ref.includes('$') && !stages.has(ref)) {
            add('image', file, imageName(ref), i + 1, { ref, manager: 'dockerfile' });
          }
          if (from[2]) stages.add(from[2]);
        }
        if (/https:\/\/registry\.npmjs\.org\/@pnpm\//.test(text)) add('download', file, 'pnpm', i + 1);
      });
    }
    if (/\.ya?ml$/.test(file) && !file.startsWith('.github/')) {
      lines.forEach((text, i) => {
        const image = text.match(/^\s*-?\s*image:\s*["']?([^\s"'{}]+)["']?\s*$/);
        if (image) add('image', file, imageName(image[1]), i + 1, { ref: image[1] });
        // Helm values split the image into repository and tag.
        const repo = text.match(/^\s*repository:\s*["']?([^\s"'{}]+)["']?\s*$/);
        if (repo && /(^|\/)values\.ya?ml$/.test(file)) {
          add('image', file, repo[1], i + 1, { ref: repo[1], manager: 'helm-values' });
        }
      });
    }
    if (/^\.github\/workflows\/.+\.ya?ml$/.test(file)) {
      lines.forEach((text, i) => {
        const uses = text.match(/^\s*-?\s*uses:\s*(\S+)/);
        if (uses) add('action', file, uses[1].split('@')[0], i + 1, { ref: uses[1] });
        const version = text.match(/^\s*([A-Z][A-Z0-9_]*_VERSION):\s*\S+/);
        if (version) add('version', file, version[1], i + 1);
      });
    }
    if (file === 'scripts/ci/install-helm.sh') {
      lines.forEach((text, i) => {
        const version = text.match(/^([A-Z][A-Z0-9_]*_VERSION)=\S+/);
        if (version) add('version', file, version[1], i + 1);
      });
    }
    if (DEFAULT_PATTERNS.pip_requirements.map(toRegExp).some((re) => re.test(file))) add('pip', file, base, 0);
    if (file === 'CHANGELOG.md') continue;
    lines.forEach((text, i) => {
      for (const m of text.matchAll(/(?:^|[\s"'=])((?:docker\.io\/)?(?:library\/)?traefik:(?:v?\d|latest)[^\s"'`),]*)/g)) {
        add('traefik', file, 'traefik', i + 1, { ref: m[1] });
      }
    });
  }
  return out;
}

function ignoredReason(source) {
  for (const [key, reason] of Object.entries(IGNORED)) {
    const [kind, filePattern, dep] = key.split(' ');
    const fileRe = new RegExp('^' + filePattern.replace(/\./g, '\\.').replace(/\*/g, '.*') + '$');
    if (kind === source.kind && fileRe.test(source.file) && (dep === '*' || dep === source.dep)) return reason;
  }
  return null;
}

const groupFor = (config, manager) =>
  config.packageRules.find((r) => r.groupName && r.matchManagers?.includes(manager))?.groupName;

function dockerGroup(config, dep) {
  const rule = config.packageRules.find((r) => {
    if (!r.groupName || !r.matchDatasources?.includes('docker')) return false;
    const names = r.matchDepNames ?? [];
    const positive = names.filter((n) => !n.startsWith('!'));
    const negative = names.filter((n) => n.startsWith('!')).map((n) => n.slice(1));
    if (positive.length > 0 && !positive.includes(dep)) return false;
    return !negative.includes(dep);
  });
  return rule?.groupName;
}

function customManagerReads(config, file, text) {
  return (config.customManagers ?? []).some(
    (cm) =>
      cm.customType === 'regex' &&
      cm.datasourceTemplate === 'docker' &&
      cm.managerFilePatterns.map(toRegExp).some((re) => re.test(file)) &&
      // Renovate applies each match string to the whole file with the g flag only.
      cm.matchStrings.some((s) => new RegExp(s, 'g').test(text)),
  );
}

// The group that updates a source, or the reason none is needed.
function coverage(config, source) {
  const ignored = ignoredReason(source);
  if (ignored) return { ignored };
  switch (source.kind) {
    case 'gomod':
      return reads(config, 'gomod', source.file) ? { group: groupFor(config, 'gomod') } : {};
    case 'pnpm':
      return reads(config, 'npm', source.file) ? { group: groupFor(config, 'npm') } : {};
    case 'pip':
      return reads(config, 'pip_requirements', source.file) ? { group: groupFor(config, 'pip_requirements') } : {};
    case 'action':
      if (source.ref.startsWith('./')) return { ignored: 'local workflow' };
      if (config.ignoreDeps?.some((d) => source.dep === d || source.dep.startsWith(d + '/'))) {
        return { ignored: 'listed in ignoreDeps' };
      }
      return reads(config, 'github-actions', source.file) ? { group: groupFor(config, 'github-actions') } : {};
    case 'image':
    case 'traefik': {
      if (config.ignoreDeps?.includes(source.dep)) return { ignored: 'listed in ignoreDeps' };
      const managers = source.manager ? [source.manager] : ['docker-compose', 'kubernetes', 'helm-values'];
      const line = read(source.file).split('\n')[source.line - 1] ?? '';
      const covered = managers.some((m) => reads(config, m, source.file)) || customManagerReads(config, source.file, line);
      return covered ? { group: dockerGroup(config, source.dep) } : {};
    }
    default:
      return {};
  }
}

test('renovate.json exists and is valid JSON', () => {
  loadConfig();
});

test('every dependency source is covered by a group or explicitly ignored', () => {
  const config = loadConfig();
  const found = sources();
  for (const kind of ['gomod', 'pnpm', 'image', 'action']) {
    assert.ok(found.some((s) => s.kind === kind), `no ${kind} sources found; the inventory is broken`);
  }
  const uncovered = found
    .filter((s) => {
      const c = coverage(config, s);
      return !c.ignored && !c.group;
    })
    .map((s) => `${s.file}:${s.line} ${s.kind} ${s.dep}`);
  assert.deepEqual(uncovered, [], `sources Renovate would not update:\n${uncovered.join('\n')}`);
});

test('every IGNORED entry still matches a source', () => {
  const found = sources();
  for (const [key, reason] of Object.entries(IGNORED)) {
    assert.ok(found.some((s) => ignoredReason(s) === reason), `IGNORED entry "${key}" matches nothing; remove it`);
  }
});

test('every traefik image reference carries a version tag and a digest', () => {
  const bad = sources()
    .filter((s) => s.kind === 'traefik')
    .filter((s) => !/^(?:docker\.io\/)?(?:library\/)?traefik:v\d+\.\d+\.\d+@sha256:[a-f0-9]{64}$/.test(s.ref))
    .map((s) => `${s.file}:${s.line} ${s.ref}`);
  assert.deepEqual(bad, [], `use traefik:vX.Y.Z@sha256:<digest>:\n${bad.join('\n')}`);
});

test('base images in Dockerfiles are pinned by digest', () => {
  const bad = sources()
    .filter((s) => s.kind === 'image' && s.manager === 'dockerfile' && !OWN_IMAGES.includes(s.dep))
    .filter((s) => !/@sha256:[a-f0-9]{64}$/.test(s.ref))
    .map((s) => `${s.file}:${s.line} ${s.ref}`);
  assert.deepEqual(bad, [], bad.join('\n'));
});

test('update policy', () => {
  const config = loadConfig();
  assert.deepEqual(config.baseBranchPatterns, ['dev-dashboard'], 'pull requests go to dev-dashboard only');
  for (const preset of ['config:best-practices', ':semanticCommits', ':dependencyDashboard']) {
    assert.ok(config.extends.includes(preset), `extends ${preset}`);
  }
  assert.equal(config.semanticCommitType, 'chore');
  assert.equal(config.semanticCommitScope, 'deps');
  assert.equal(config.prConcurrentLimit, 1, 'one open update pull request at a time');
  assert.ok(config.postUpdateOptions.includes('gomodTidy'));
  for (const image of OWN_IMAGES) assert.ok(config.ignoreDeps.includes(image), `${image} must be in ignoreDeps`);

  const text = read(CONFIG);
  assert.doesNotMatch(text, /"automerge"\s*:\s*true/, 'no automatic merge');
  assert.doesNotMatch(text, /automergeType|platformAutomerge|"main"/, 'no automatic merge and nothing aimed at main');

  for (const group of ['go modules', 'pnpm dependencies', 'github actions', 'container images', 'traefik stable']) {
    assert.ok(config.packageRules.some((r) => r.groupName === group), `group "${group}" is missing`);
  }

  const traefik = config.packageRules.find((r) => r.groupName === 'traefik stable');
  assert.deepEqual(traefik.schedule, ['at any time']);
  assert.equal(traefik.ignoreUnstable, true);
  assert.equal(traefik.minimumReleaseAge, null);
  assert.equal(traefik.prConcurrentLimit, 0, 'a Traefik release does not wait for another open update');

  const approves = (pred) => config.packageRules.some((r) => r.dependencyDashboardApproval === true && pred(r));
  assert.ok(approves((r) => r.matchUpdateTypes?.includes('major')), 'major updates need approval');
  for (const dep of ['go', 'golang', 'node', 'pnpm']) {
    assert.ok(approves((r) => r.matchDepNames?.includes(dep)), `${dep} updates need approval`);
  }
  assert.ok(
    config.packageRules.some((r) => r.matchDepNames?.includes('node') && r.allowedVersions === '<25'),
    'Node stays on 24',
  );
});
