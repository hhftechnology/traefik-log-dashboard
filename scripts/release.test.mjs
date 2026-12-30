// Tests for scripts/release.mjs. Every git, gh, docker and git-cliff call
// goes to a small fake of the repository, GitHub and the two registries, so
// nothing here reaches the network or writes a real tag. The attribution
// check is the real scripts/ci/attribution.sh.
import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { inert, isDevMerge, release, renderNotes, settings, validateManifest } from './release.mjs';

const REPO_ROOT = join(dirname(fileURLToPath(import.meta.url)), '..');
const REPO = 'hhftechnology/traefik-log-dashboard';
const sha = (s) => createHash('sha1').update(s).digest('hex');
const dig = (s) => `sha256:${createHash('sha256').update(s).digest('hex')}`;

// Commits: LAST is v3.1.1 on main; FEAT and SOURCE are on dev-dashboard;
// MERGE merges SOURCE into main.
const LAST = sha('last');
const FEAT = sha('feat');
const SOURCE = sha('source');
const MERGE = sha('merge');
const OTHER = sha('other');
const STRAY = sha('stray');
const SIDE = sha('side');

const OLD = { agent: dig('agent-v3'), dashboard: dig('dashboard-v3') };
const PLATFORMS = ['linux/amd64', 'linux/arm64', 'linux/arm/v7'];
const IMAGES = { agent: 'traefik-log-dashboard-agent', dashboard: 'traefik-log-dashboard' };
const CLI_TARGETS = ['darwin-amd64', 'darwin-arm64', 'freebsd-amd64', 'freebsd-arm64', 'linux-386',
  'linux-amd64', 'linux-arm64', 'linux-armv7', 'windows-386.exe', 'windows-amd64.exe', 'windows-arm64.exe'];

function index(name, platforms = PLATFORMS) {
  const manifests = platforms.map((p) => {
    const [os, architecture, variant] = p.split('/');
    return { digest: dig(`${name}-${p}`), platform: { os, architecture, ...(variant ? { variant } : {}) } };
  });
  manifests.push({
    digest: dig(`${name}-attestation`),
    platform: { os: 'unknown', architecture: 'unknown' },
    annotations: { 'vnd.docker.reference.type': 'attestation-manifest' },
  });
  return { schemaVersion: 2, mediaType: 'application/vnd.oci.image.index.v1+json', digest: dig(`${name}-index`), manifests };
}

class Failure extends Error {
  constructor(message, status = 1) {
    super(message);
    this.status = status;
  }
}

// A repository, GitHub and two registries in memory.
function world(change = (w) => w) {
  const w = {
    commits: {
      [LAST]: { parents: [], tree: 't-last', message: 'chore(release): v3.1.1' },
      [FEAT]: { parents: [LAST], tree: 't-feat', message: 'feat(api)!: replace the API' },
      [SOURCE]: {
        parents: [FEAT], tree: 't-source',
        message: 'fix(web): thank @octocat for the report\n\nAdapted from #129 by Ada Lovelace',
      },
      [MERGE]: { parents: [LAST, SOURCE], tree: 't-source', message: 'Merge pull request #400 from hhftechnology/dev-dashboard' },
      [OTHER]: { parents: [LAST], tree: 't-other', message: 'docs: fix a typo' },
      [SIDE]: { parents: [LAST], tree: 't-side', message: 'feat: side branch' },
      [STRAY]: { parents: [LAST, SIDE], tree: 't-side', message: "Merge branch 'side'" },
    },
    tags: { 'v3.1.1': LAST },
    head: MERGE,
    originMain: MERGE,
    originDev: SOURCE,
    releases: [],
    nextRelease: 1,
    registry: new Map(), // "<repo>:<tag>" -> digest
    blobs: new Map(), // "<repo>@<digest>" -> index
    devRuns: [{ databaseId: 42, event: 'push', headSha: SOURCE, conclusion: 'success' }],
    built: 'v4.0.0',
    scans: true,
    cliBreak: null,
    traefikLatest: 'v3.9.0',
    cliffOutput: '### Features\n\n- **api**: replace the API\n\n### Fixes\n\n- **web**: thank @octocat for the report\n',
    calls: [],
    failOn: null, // (file, args) -> true to fail that call once
  };
  for (const [component, image] of Object.entries(IMAGES)) {
    const idx = index(`${component}-${w.built}`);
    w[`index_${component}`] = idx;
    for (const registry of ['docker.io', 'ghcr.io']) {
      const repo = `${registry}/hhftechnology/${image}`;
      w.blobs.set(`${repo}@${idx.digest}`, idx);
      w.registry.set(`${repo}:dev-${SOURCE}`, idx.digest);
      const old = { ...index(`${component}-v3`), digest: OLD[component] };
      w.blobs.set(`${repo}@${OLD[component]}`, old);
      w.registry.set(`${repo}:3.1.1`, OLD[component]);
      w.registry.set(`${repo}:latest`, OLD[component]);
    }
  }
  change(w);
  w.run = (file, args, opts = {}) => fake(w, file, args, opts);
  return w;
}

function ancestors(w, commit) {
  const seen = new Set();
  const stack = [commit];
  while (stack.length) {
    const c = stack.pop();
    if (seen.has(c) || !w.commits[c]) continue;
    seen.add(c);
    stack.push(...w.commits[c].parents);
  }
  return seen;
}

function releaseByTag(w, tag) {
  const r = w.releases.find((x) => x.tag_name === tag);
  if (!r) throw new Failure(`release not found: ${tag}`);
  return r;
}

function fake(w, file, args, opts) {
  w.calls.push([file, ...args]);
  if (w.failOn && w.failOn(file, args)) {
    w.failOn = null;
    throw new Failure(`injected failure: ${file} ${args.join(' ')}`);
  }
  const a = args.join(' ');
  if (file === 'git') {
    if (a === 'rev-parse HEAD') return w.head;
    if (a === 'rev-parse --verify -q refs/remotes/origin/main') return w.originMain;
    if (a === 'rev-parse --verify -q refs/remotes/origin/dev-dashboard') return w.originDev;
    if (args[0] === 'show' && args[1] === '-s' && args[2] === '--format=%P') return w.commits[args[3]].parents.join(' ');
    if (args[0] === 'merge-base' && args[1] === '--is-ancestor') {
      if (!ancestors(w, args[3]).has(args[2])) throw new Failure('not an ancestor');
      return '';
    }
    if (args[0] === 'rev-parse' && args.length === 2 && args[1].endsWith('^{tree}')) {
      return w.commits[args[1].slice(0, -7)].tree;
    }
    if (a === 'tag --list') return Object.keys(w.tags).join('\n');
    if (args[0] === 'rev-parse' && args[1] === '-q' && args[2] === '--verify') {
      const m = /^refs\/tags\/(.+)\^\{commit\}$/.exec(args[3]);
      if (m && w.tags[m[1]]) return w.tags[m[1]];
      throw new Failure('no such tag');
    }
    if (args[0] === 'log' && args[1] === '--no-merges') {
      const range = args[3];
      const [from, to] = range.includes('..') ? range.split('..') : [null, range];
      const fromCommit = from ? (w.tags[from] ?? from) : null;
      const exclude = fromCommit ? ancestors(w, fromCommit) : new Set();
      return [...ancestors(w, to)]
        .filter((c) => !exclude.has(c) && w.commits[c].parents.length < 2)
        .map((c) => `${w.commits[c].message}\0`).join('\n');
    }
  }
  if (file === 'docker' && args[0] === 'buildx' && args[1] === 'imagetools') {
    if (args[2] === 'inspect') {
      const ref = args[3];
      let found;
      if (ref.includes('@')) {
        found = w.blobs.get(ref);
      } else {
        const digest = w.registry.get(ref);
        const repo = ref.slice(0, ref.lastIndexOf(':'));
        found = digest && w.blobs.get(`${repo}@${digest}`);
      }
      if (!found) throw new Failure(`${ref}: not found`);
      return JSON.stringify(found);
    }
    if (args[2] === 'create' && args[3] === '-t') {
      const target = args[4];
      const src = args[5];
      if (!w.blobs.has(src)) throw new Failure(`${src}: not found`);
      const repo = target.slice(0, target.lastIndexOf(':'));
      if (!src.startsWith(`${repo}@`)) throw new Failure('cross-repository copy');
      w.registry.set(target, src.slice(src.indexOf('@') + 1));
      return '';
    }
  }
  if (file === 'gh') {
    if (args[0] === 'api' && args.includes('--slurp')) {
      return JSON.stringify([w.releases.map((r) => ({ ...r, assets: Object.keys(r.assets).map((name) => ({ name })) }))]);
    }
    if (a === 'api repos/traefik/traefik/releases/latest --jq .tag_name') return w.traefikLatest;
    if (args[0] === 'run' && args[1] === 'list') {
      return JSON.stringify(w.devRuns.filter((r) => r.headSha === args[args.indexOf('--commit') + 1]));
    }
    if (args[0] === 'run' && args[1] === 'download') {
      const dir = args[args.indexOf('--dir') + 1];
      for (const component of Object.keys(IMAGES)) {
        const d = join(dir, `digest-${component}`);
        mkdirSync(d, { recursive: true });
        writeFileSync(join(d, `${component}.digest`), `${component} ${w[`index_${component}`].digest} ${w.built}\n`);
        if (w.scans) {
          const s = join(dir, `scan-${component}`);
          mkdirSync(s, { recursive: true });
          for (const arch of ['amd64', 'arm64', 'armv7']) {
            writeFileSync(join(s, `${component}-${arch}.json`), JSON.stringify({ SchemaVersion: 2, ArtifactName: `/x/${component}-${arch}.tar`, Results: [] }));
          }
        }
      }
      const cli = join(dir, 'cli-dist');
      mkdirSync(cli, { recursive: true });
      const sums = [];
      for (const target of CLI_TARGETS) {
        const name = `traefik-log-dashboard-cli-${w.built}-${target}`;
        const body = `binary ${target}`;
        writeFileSync(join(cli, name), body);
        sums.push(`${createHash('sha256').update(body).digest('hex')}  ${name}`);
      }
      writeFileSync(join(cli, 'SHA256SUMS'), `${sums.join('\n')}\n`);
      if (w.cliBreak) w.cliBreak(cli);
      return '';
    }
    if (args[0] === 'attestation' && args[1] === 'verify') return '';
    if (args[0] === 'release' && args[1] === 'create') {
      const notes = readFileSync(args[args.indexOf('--notes-file') + 1], 'utf8');
      w.releases.push({
        id: w.nextRelease++, tag_name: args[2], name: args[args.indexOf('--title') + 1], draft: true, prerelease: false,
        target_commitish: args[args.indexOf('--target') + 1], body: notes, assets: {},
      });
      return '';
    }
    if (args[0] === 'release' && args[1] === 'upload') {
      const r = releaseByTag(w, args[2]);
      for (const f of args.slice(3).filter((x) => !x.startsWith('--'))) r.assets[basename(f)] = readFileSync(f, 'utf8');
      return '';
    }
    if (args[0] === 'release' && args[1] === 'download') {
      const r = releaseByTag(w, args[2]);
      const name = args[args.indexOf('--pattern') + 1];
      const dir = args[args.indexOf('--dir') + 1];
      if (!(name in r.assets)) throw new Failure('no assets match the file pattern');
      mkdirSync(dir, { recursive: true });
      writeFileSync(join(dir, name), r.assets[name]);
      return '';
    }
    if (args[0] === 'release' && args[1] === 'edit' && args.includes('--draft=false')) {
      const r = releaseByTag(w, args[2]);
      r.draft = false;
      w.tags[r.tag_name] = r.target_commitish;
      return '';
    }
  }
  if (file === 'git-cliff') return w.cliffOutput;
  if (file === 'bash') {
    return execFileSync('bash', args, { cwd: opts.cwd, input: opts.input, encoding: 'utf8', stdio: ['pipe', 'pipe', 'pipe'] });
  }
  throw new Error(`unexpected call: ${file} ${a}`);
}

const WRITES = (w) => w.calls.filter(([file, ...args]) =>
  (file === 'gh' && args[0] === 'release' && ['create', 'upload', 'edit'].includes(args[1])) ||
  (file === 'docker' && args[2] === 'create'));

const CHANGELOG = `# Changelog

## [Unreleased]

## [4.0.0] - 2027-01-15

### Changed

- **New API**: the dashboard serves /api/v1 (reported by @someone).

## [3.1.1] - 2026-04-14

### Fixed

- Old fix.
`;

// A repository checkout with the files the script reads.
function checkout({ changelog = CHANGELOG, minimumSafe } = {}) {
  const root = mkdtempSync(join(tmpdir(), 'release-root-'));
  for (const f of ['api/release/release-manifest.schema.json', 'scripts/ci/attribution.sh', '.githooks/commit-msg',
    'agent/pkg/logs/testdata/traefik/compose.fixtures.yml', 'release/compatibility.txt', 'cliff.toml']) {
    mkdirSync(join(root, dirname(f)), { recursive: true });
    cpSync(join(REPO_ROOT, f), join(root, f));
  }
  mkdirSync(join(root, 'release'), { recursive: true });
  writeFileSync(join(root, 'release/minimum-safe.json'),
    JSON.stringify(minimumSafe ?? { dashboard: 'v3.1.1', agent: 'v3.1.1', cli: 'v3.1.1' }));
  writeFileSync(join(root, 'CHANGELOG.md'), changelog);
  writeFileSync(join(root, 'api/openapi.yaml'), 'openapi: 3.1.0\ninfo:\n  title: x\n  version: 1.0.0-draft\npaths: {}\n');
  return root;
}

function env(over = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'release-env-'));
  const event = join(dir, 'event.json');
  writeFileSync(event, JSON.stringify({ forced: over.forced ?? false, deleted: false, before: LAST, after: MERGE }));
  return {
    GITHUB_EVENT_NAME: 'push',
    GITHUB_REF: 'refs/heads/main',
    GITHUB_REPOSITORY: REPO,
    GITHUB_SHA: MERGE,
    BEFORE_SHA: LAST,
    GITHUB_EVENT_PATH: event,
    GITHUB_STEP_SUMMARY: join(dir, 'summary.md'),
    RELEASE_JOURNAL: join(dir, 'journal.txt'),
    RELEASE_ALLOW_MAJOR: '4',
    PROMOTE_IMAGES: 'true',
    ...over,
  };
}

function go(w, e = env(), root = checkout()) {
  return release(e, { run: w.run, root, work: mkdtempSync(join(tmpdir(), 'release-work-')), log: () => {} });
}

const tagOf = (w, image, tag, registry = 'docker.io') => w.registry.get(`${registry}/hhftechnology/${image}:${tag}`);

test('a full release promotes both images on both registries and publishes last', () => {
  const w = world();
  const e = env();
  const result = go(w, e);
  assert.match(result, /Published v4\.0\.0/);
  for (const registry of ['docker.io', 'ghcr.io']) {
    for (const [component, image] of Object.entries(IMAGES)) {
      for (const alias of ['v4.0.0', 'stable', 'latest']) {
        assert.equal(tagOf(w, image, alias, registry), w[`index_${component}`].digest, `${registry} ${image}:${alias}`);
      }
    }
  }
  const writes = WRITES(w);
  assert.deepEqual(writes.at(-1).slice(0, 4), ['gh', 'release', 'edit', 'v4.0.0']);
  assert.ok(writes.at(-1).includes('--draft=false'));
  // Order: versions first, agent before dashboard, Docker Hub before GHCR.
  const created = writes.filter(([f]) => f === 'docker').map((c) => c[5]);
  assert.equal(created.length, 12);
  assert.deepEqual(created.slice(0, 4), [
    'docker.io/hhftechnology/traefik-log-dashboard-agent:v4.0.0',
    'ghcr.io/hhftechnology/traefik-log-dashboard-agent:v4.0.0',
    'docker.io/hhftechnology/traefik-log-dashboard:v4.0.0',
    'ghcr.io/hhftechnology/traefik-log-dashboard:v4.0.0',
  ]);
  assert.match(created.at(-1), /^ghcr\.io\/hhftechnology\/traefik-log-dashboard:latest$/);
  // Only imagetools create writes images: nothing builds or pushes.
  assert.ok(!w.calls.some(([f, ...a]) => f === 'docker' && ['build', 'push'].includes(a[0] === 'buildx' ? a[1] : a[0])));
  const r = w.releases[0];
  assert.equal(r.target_commitish, MERGE);
  assert.ok(r.body.includes(`<!-- hhf-dev-merge ${MERGE} -->`));
  for (const asset of ['release.json', 'CHANGELOG.md', 'SHA256SUMS', 'release-journal.txt']) assert.ok(asset in r.assets, asset);
  assert.equal(Object.keys(r.assets).filter((n) => n.startsWith('traefik-log-dashboard-cli-')).length, 11);
  const manifest = JSON.parse(r.assets['release.json']);
  assert.deepEqual(validateManifest(JSON.parse(readFileSync(join(REPO_ROOT, 'api/release/release-manifest.schema.json'), 'utf8')), manifest), []);
  assert.equal(manifest.version, 'v4.0.0');
  assert.equal(manifest.revision, SOURCE);
  assert.equal(manifest.merge, MERGE);
  assert.equal(manifest.apiVersion, '1.0.0-draft');
  assert.deepEqual(manifest.previous, { tag: 'v3.1.1', images: OLD });
  assert.equal(manifest.traefik.tag, 'v3.8.2');
  assert.equal(r.assets['CHANGELOG.md'], CHANGELOG);
  // The newer Traefik is a warning, not a stop.
  assert.match(readFileSync(e.GITHUB_STEP_SUMMARY, 'utf8'), /Traefik v3\.9\.0 is newer than v3\.8\.2/);
});

test('an unrelated main commit is a no-op', () => {
  const w = world((x) => { x.head = OTHER; x.originMain = OTHER; });
  assert.match(go(w, env({ GITHUB_SHA: OTHER })), /Not a dev merge/);
  assert.deepEqual(WRITES(w), []);
});

test('a merge of a branch other than dev-dashboard stops without writing', () => {
  const w = world((x) => { x.head = STRAY; x.originMain = STRAY; });
  assert.match(go(w, env({ GITHUB_SHA: STRAY })), /Not a dev merge/);
  assert.deepEqual(WRITES(w), []);
});

test('a forced push stops', () => {
  const w = world();
  assert.throws(() => go(w, env({ forced: true })), /forced/);
  assert.deepEqual(WRITES(w), []);
});

test('a draft for this merge that targets another commit stops', () => {
  const w = world((x) => x.releases.push({
    id: 9, tag_name: 'v4.0.0', draft: true, prerelease: false, target_commitish: OTHER,
    body: `<!-- hhf-dev-merge ${MERGE} -->\n`, assets: {},
  }));
  assert.throws(() => go(w), /targets .* not this merge/);
  assert.deepEqual(WRITES(w), []);
});

test('a version tag or release that exists for another commit stops', () => {
  // A release of v4.0.0 for another merge, its tag not fetched yet.
  const w = world((x) => x.releases.push({
    id: 7, tag_name: 'v4.0.0', draft: false, prerelease: false, target_commitish: OTHER,
    body: `<!-- hhf-dev-merge ${OTHER} -->\n`, assets: {},
  }));
  assert.throws(() => go(w), /release named v4\.0\.0 already exists for another merge/);
  assert.deepEqual(WRITES(w), []);
  // The tag itself on a commit main does not hold.
  const tagged = world((x) => { x.tags['v4.0.0'] = OTHER; });
  assert.throws(() => go(tagged), /v4\.0\.0 already exists on|Behind the latest release/);
  assert.deepEqual(WRITES(tagged), []);
});

test('a source older than the latest release stops', () => {
  // v4.0.0 already released from SOURCE; a new merge brings only FEAT.
  const M1 = MERGE;
  const M2 = sha('merge-2');
  const w = world((x) => {
    x.tags['v4.0.0'] = M1;
    x.commits[M2] = { parents: [M1, FEAT], tree: 't-feat', message: 'Merge' };
    x.head = M2;
    x.originMain = M2;
    x.originDev = SOURCE;
  });
  assert.throws(() => go(w, env({ GITHUB_SHA: M2, BEFORE_SHA: M1 })), /Behind the latest release/);
  assert.deepEqual(WRITES(w), []);
});

test('a candidate built as another version stops', () => {
  const w = world((x) => { x.built = 'v3.2.0'; });
  assert.throws(() => go(w), /built as v3\.2\.0.*Rebuild dev-dashboard/s);
  assert.deepEqual(WRITES(w), []);
});

test('merged files that differ from the dev build stop', () => {
  const w = world((x) => { x.commits[MERGE].tree = 't-other'; });
  assert.throws(() => go(w), /merged files differ/i);
  assert.deepEqual(WRITES(w), []);
});

test('a missing or an extra platform stops', () => {
  for (const platforms of [['linux/amd64', 'linux/arm64'], [...PLATFORMS, 'linux/riscv64']]) {
    const w = world((x) => {
      const idx = index('agent-short', platforms);
      x.index_agent = idx;
      for (const registry of ['docker.io', 'ghcr.io']) x.blobs.set(`${registry}/hhftechnology/${IMAGES.agent}@${idx.digest}`, idx);
    });
    assert.throws(() => go(w), /platforms/);
    assert.deepEqual(WRITES(w), []);
  }
});

test('a version tag on a registry that points elsewhere stops before any write', () => {
  const w = world((x) => x.registry.set(`ghcr.io/hhftechnology/${IMAGES.dashboard}:v4.0.0`, OLD.dashboard));
  assert.throws(() => go(w), /ghcr\.io\/hhftechnology\/traefik-log-dashboard:v4\.0\.0 already points to/);
  assert.deepEqual(WRITES(w), []);
});

test('a rerun after a full publish only verifies', () => {
  const w = world();
  go(w);
  const before = WRITES(w).length;
  assert.match(go(w), /Already published v4\.0\.0/);
  assert.equal(WRITES(w).length, before);
  // A tag moved behind the release's back fails the check.
  w.registry.set(`docker.io/hhftechnology/${IMAGES.agent}:v4.0.0`, OLD.agent);
  assert.throws(() => go(w), /docker\.io\/hhftechnology\/traefik-log-dashboard-agent:v4\.0\.0/);
});

test('the journal records every alias before the first image write', () => {
  const w = world();
  const e = env();
  go(w, e);
  const journal = w.releases[0].assets['release-journal.txt'];
  assert.match(journal, new RegExp(`docker\\.io/hhftechnology/traefik-log-dashboard:latest ${OLD.dashboard}`));
  assert.match(journal, /ghcr\.io\/hhftechnology\/traefik-log-dashboard-agent:stable none/);
  assert.equal(journal.trim().split('\n').filter((l) => !l.startsWith('#')).length, 12);
  assert.equal(readFileSync(e.RELEASE_JOURNAL, 'utf8'), journal);
  const uploads = WRITES(w).map((c, i) => [c, i]);
  const journalAt = uploads.find(([c]) => c[2] === 'upload' && c.some((x) => x.endsWith('release-journal.txt')))[1];
  const firstImage = uploads.find(([c]) => c[0] === 'docker')[1];
  assert.ok(journalAt < firstImage);
  assert.match(readFileSync(e.GITHUB_STEP_SUMMARY, 'utf8'), /traefik-log-dashboard:latest/);
});

test('an interrupted promotion resumes from the draft and keeps the first journal', () => {
  const w = world((x) => {
    x.failOn = (file, args) => file === 'docker' && args[2] === 'create' && args[4].endsWith('traefik-log-dashboard:stable');
  });
  assert.throws(() => go(w), /injected failure/);
  assert.equal(w.releases[0].draft, true);
  const first = w.releases[0].assets['release-journal.txt'];
  assert.match(go(w), /Published v4\.0\.0/);
  assert.equal(w.releases.length, 1);
  assert.equal(w.releases[0].assets['release-journal.txt'], first);
  assert.equal(tagOf(w, IMAGES.dashboard, 'latest', 'ghcr.io'), w.index_dashboard.digest);
});

test('a resume stops when an alias moved to a digest the journal does not know', () => {
  const w = world((x) => {
    x.failOn = (file, args) => file === 'docker' && args[2] === 'create' && args[4].endsWith('agent:stable');
  });
  assert.throws(() => go(w), /injected failure/);
  w.registry.set(`docker.io/hhftechnology/${IMAGES.dashboard}:latest`, dig('someone-else'));
  assert.throws(() => go(w), /neither its journaled previous .* nor this release/);
});

test('@ mentions are inert in the notes and no attribution passes', () => {
  const w = world();
  go(w);
  const body = w.releases[0].body;
  assert.ok(!/(^|[^\w`＠])@[A-Za-z0-9]/m.test(body.replace(/<!--.*?-->/g, '')), body);
  assert.match(body, /＠octocat/);
  assert.match(body, /＠someone/);
  assert.equal(inert('mail discourse@hhf.technology, ping @team/sub and `@code`'), 'mail discourse@hhf.technology, ping ＠team/sub and `@code`');
  // A co-author trailer, spelled in pieces so this file passes the same check.
  const trailer = ['Co', 'authored', 'by'].join('-');
  const blocked = world((x) => { x.cliffOutput += `\n${trailer}: Someone <a@b.c>\n`; });
  assert.throws(() => go(blocked), /attribution/i);
  assert.deepEqual(WRITES(blocked), []);
});

test('a new major without RELEASE_ALLOW_MAJOR stops', () => {
  const w = world();
  assert.throws(() => go(w, env({ RELEASE_ALLOW_MAJOR: '' })), /RELEASE_ALLOW_MAJOR=4/);
  assert.deepEqual(WRITES(w), []);
});

test('a major release carries the clean-break block with the previous digests', () => {
  const w = world();
  go(w);
  const body = w.releases[0].body;
  assert.match(body, /new major release/i);
  assert.ok(body.includes(`docker.io/hhftechnology/traefik-log-dashboard@${OLD.dashboard}`));
  assert.ok(body.includes(`docker.io/hhftechnology/traefik-log-dashboard-agent@${OLD.agent}`));
  assert.match(body, /README\.md#upgrading-from-v3/);
  assert.match(body, /Adapted from #129 by Ada Lovelace/);
  const notes = renderNotes({
    repository: REPO, version: 'v4.0.1', last: 'v4.0.0', merge: MERGE, source: SOURCE, section: '### Fixed\n\n- x',
    commits: '- fix', credits: [], previous: null, major: false, images: [], traefik: { tag: 'v3.8.2', digest: dig('t') },
  });
  assert.doesNotMatch(notes, /new major release/i);
  // Notes too long for a release page are cut at a line, never past 125,000.
  const long = renderNotes({
    repository: REPO, version: 'v4.0.1', last: 'v4.0.0', merge: MERGE, source: SOURCE,
    section: Array.from({ length: 4000 }, (_, i) => `- change number ${i} with some words to make it long`).join('\n'),
    commits: Array.from({ length: 4000 }, (_, i) => `- commit ${i}`).join('\n'), credits: [], previous: null, major: false,
    images: [], traefik: { tag: 'v3.8.2', digest: dig('t') },
  });
  assert.ok(long.length <= 125000, String(long.length));
  assert.match(long, /CHANGELOG\.md, attached below, has all of it/);
  assert.match(long, /## Images/);
  assert.match(long, /All changes since v4\.0\.0/);
  assert.doesNotMatch(long, /- change number 3999/);
});

test('missing dev artifacts, scans or bad CLI checksums stop', () => {
  const noRun = world((x) => { x.devRuns = []; });
  assert.throws(() => go(noRun), /No successful dev-dashboard build/);
  const noScan = world((x) => { x.scans = false; });
  assert.throws(() => go(noScan), /scan report/);
  const badSum = world((x) => { x.cliBreak = (dir) => writeFileSync(join(dir, 'traefik-log-dashboard-cli-v4.0.0-linux-amd64'), 'changed'); });
  assert.throws(() => go(badSum), /SHA256SUMS/);
  const extra = world((x) => { x.cliBreak = (dir) => writeFileSync(join(dir, 'notes.txt'), 'x'); });
  assert.throws(() => go(extra), /CLI/);
  for (const w of [noRun, noScan, badSum, extra]) assert.deepEqual(WRITES(w), []);
});

test('a changelog without a section for the version stops', () => {
  const w = world();
  assert.throws(() => go(w, env(), checkout({ changelog: '# Changelog\n\n## [Unreleased]\n\n- x\n' })), /CHANGELOG\.md has no section for 4\.0\.0/);
  assert.deepEqual(WRITES(w), []);
});

test('a minimum safe version above the release stops', () => {
  const w = world();
  assert.throws(() => go(w, env(), checkout({ minimumSafe: { dashboard: 'v4.1.0', agent: 'v4.0.0', cli: 'v4.0.0' } })), /minimum safe/i);
});

test('a dry run reads everything and writes nothing', () => {
  const w = world();
  const work = mkdtempSync(join(tmpdir(), 'release-dry-'));
  const result = release(env({ RELEASE_DRY_RUN: 'true' }), { run: w.run, root: checkout(), work, log: () => {} });
  assert.match(result, /Dry run: v4\.0\.0/);
  assert.deepEqual(WRITES(w), []);
  assert.ok(existsSync(join(work, 'notes.md')));
  assert.ok(existsSync(join(work, 'assets', 'release.json')));
});

test('a dev merge needs two parents, the previous main head first and a dev commit second', () => {
  const onDev = (c) => c === SOURCE;
  assert.equal(isDevMerge({ parents: [LAST, SOURCE], before: LAST, onDev }), true);
  assert.equal(isDevMerge({ parents: [LAST], before: LAST, onDev }), false);
  assert.equal(isDevMerge({ parents: [OTHER, SOURCE], before: LAST, onDev }), false);
  assert.equal(isDevMerge({ parents: [LAST, SIDE], before: LAST, onDev }), false);
});

test('only a rehearsal repository may override the images and registries', () => {
  const dir = mkdtempSync(join(tmpdir(), 'release-config-'));
  const file = join(dir, 'c.json');
  writeFileSync(file, JSON.stringify({ namespace: 'rehearsal', registries: ['localhost:5000'] }));
  const read = (p) => readFileSync(p, 'utf8');
  assert.throws(() => settings({ GITHUB_REPOSITORY: REPO, RELEASE_CONFIG: file }, read), /rehearsal/);
  const s = settings({ GITHUB_REPOSITORY: 'someone/tld-rehearsal', RELEASE_CONFIG: file }, read);
  assert.deepEqual(s.registries, ['localhost:5000']);
  assert.equal(s.namespace, 'rehearsal');
  assert.throws(() => settings({ GITHUB_REPOSITORY: 'someone/tld-rehearsal' }, read), /RELEASE_CONFIG/);
  writeFileSync(file, JSON.stringify({ registries: ['docker.io; rm -rf /'] }));
  assert.throws(() => settings({ GITHUB_REPOSITORY: 'someone/tld-rehearsal', RELEASE_CONFIG: file }, read), /registr/);
});

test('the manifest check follows the schema and its fixtures', () => {
  const schema = JSON.parse(readFileSync(join(REPO_ROOT, 'api/release/release-manifest.schema.json'), 'utf8'));
  const fixtures = join(REPO_ROOT, 'api/release/fixtures');
  assert.deepEqual(validateManifest(schema, JSON.parse(readFileSync(join(fixtures, 'valid.json'), 'utf8'))), []);
  assert.deepEqual(validateManifest(schema, JSON.parse(readFileSync(join(fixtures, 'mismatched-versions.json'), 'utf8'))), []);
  const valid = JSON.parse(readFileSync(join(fixtures, 'valid.json'), 'utf8'));
  assert.notDeepEqual(validateManifest(schema, { ...valid, extra: 1 }), []);
  assert.notDeepEqual(validateManifest(schema, { ...valid, revision: 'abc' }), []);
  assert.notDeepEqual(validateManifest(schema, { ...valid, previous: { tag: 'v3' } }), []);
  assert.notDeepEqual(validateManifest(schema, { ...valid, compatibility: '' }), []);
  assert.ok(readdirSync(fixtures).length >= 2);
});
