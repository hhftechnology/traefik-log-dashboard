#!/usr/bin/env node
// The release rehearsal: runs scripts/release.mjs, unchanged, against two
// local registries and a local Git origin, with a fake gh (fake-gh.mjs) and a
// docker that reaches only the local registries (bin/docker). Each case
// builds its own history, dev candidates and v3.1.1 images in a namespace of
// its own, so it starts from a clean state. tests/release/rehearse.sh is the
// entry point; it checks the prerequisites and calls this file.
//
//   node tests/release/rehearse.mjs seed            copy the v3.1.1 pair by digest from
//                                                   Docker Hub into the local seed (read-only)
//   node tests/release/rehearse.mjs all|R01 X03 ... run cases
//   node tests/release/rehearse.mjs list            list the cases
//
// Each case's expected stop message or final state is in cases/<id>.json;
// what it did is in $REHEARSE_OUT/<id>/ (each run's output, the gh and docker
// call logs, the release files and the registry state).
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { validateManifest } from '../../scripts/release.mjs';
import { pushCandidate, tagDigest, untag } from './registry.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '../..');
const REGISTRIES = (process.env.REHEARSE_REGISTRIES ?? 'localhost:5101,localhost:5102').split(',');
const OUT = resolve(process.env.REHEARSE_OUT ?? join(tmpdir(), 'tld-v4-rehearsal'));
const WORK = mkdtempSync(join(process.env.REHEARSE_WORK ?? tmpdir(), 'tld-rehearse-'));
const STAMP = new Date().toISOString().replace(/\D/g, '').slice(4, 14);
const REAL_DOCKER = process.env.REHEARSE_REAL_DOCKER ?? 'docker';
const GIT_CLIFF_DIR = process.env.REHEARSE_GIT_CLIFF_DIR ?? '';
const REPOSITORY = 'rehearsal/traefik-log-dashboard';
const PLATFORMS = ['linux/amd64', 'linux/arm64', 'linux/arm/v7'];
const COMPONENTS = [
  { name: 'agent', image: 'traefik-log-dashboard-agent' },
  { name: 'dashboard', image: 'traefik-log-dashboard' },
];
// The published v3.1.1 indexes (Docker Hub, read 2026-12-30). The seed copies
// them by digest, so the local copies have the same digests.
const V3 = {
  tag: '3.1.1',
  dashboard: 'sha256:f982908e6d0665fd361eeef893d50d7743be09e1c95d3a087d4f7d47a651bead',
  agent: 'sha256:4c9853d486a0e3108678fd00aeda86ce1b269c0ae1b1c2ab9e5c81760e12d53a',
};
const SEED = `${REGISTRIES[0]}/seed`;
const CLI_TARGETS = ['linux-amd64', 'linux-arm64', 'linux-armv7', 'linux-386', 'darwin-amd64', 'darwin-arm64',
  'freebsd-amd64', 'freebsd-arm64', 'windows-amd64.exe', 'windows-arm64.exe', 'windows-386.exe'];
// The files scripts/release.mjs reads from the checkout, copied from this tree.
const FILES = ['scripts/release.mjs', 'scripts/version.mjs', 'scripts/commit-format.mjs', 'scripts/ci/attribution.sh', '.githooks/commit-msg',
  'CHANGELOG.md', 'README.md', 'api/openapi.yaml', 'api/release/release-manifest.schema.json', 'release/minimum-safe.json',
  'release/compatibility.txt', 'agent/pkg/logs/testdata/traefik/compose.fixtures.yml', 'cliff.toml'];
// A line the attribution check refuses, put together here so this file holds
// no such line itself.
const GENERATOR_LINE = `${['Gener', 'ated'].join('')} by the rehearsal fixture`;

const sha256 = (buf) => createHash('sha256').update(buf).digest('hex');
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const lastLine = (r) => r.output.split('\n').pop();

function sh(file, args, opts = {}) {
  return execFileSync(file, args, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, stdio: ['ignore', 'pipe', 'pipe'], ...opts }).trim();
}

class Assert extends Error {}
function check(cond, message) {
  if (!cond) throw new Assert(message);
}

// One case's world: its origin, author clone, namespace, fake GitHub state and logs.
class World {
  constructor(id, suffix = '') {
    this.id = id;
    this.name = `${id}${suffix}`;
    this.dir = join(WORK, this.name);
    this.out = join(OUT, id, suffix ? suffix.replace(/^-/, '') : '');
    this.ns = `rh-${STAMP}-${this.name.toLowerCase()}`;
    mkdirSync(this.dir, { recursive: true });
    rmSync(this.out, { recursive: true, force: true });
    mkdirSync(this.out, { recursive: true });
    this.origin = join(this.dir, 'origin.git');
    this.author = join(this.dir, 'author');
    this.stateFile = join(this.dir, 'gh-state.json');
    this.runCount = 0;
    this.candidates = {}; // source sha -> { agent, dashboard }
    sh('git', ['init', '-q', '--bare', '-b', 'main', this.origin]);
    this.save({
      repository: REPOSITORY, releases: [], nextId: 1, runs: [], faults: {}, traefikLatest: 'v3.8.2',
      originGit: this.origin, assetsRoot: join(this.dir, 'assets'),
    });
    writeFileSync(join(this.dir, 'config.json'), JSON.stringify({ devBranch: 'dev-dashboard', namespace: this.ns, registries: REGISTRIES }));
  }

  state() { return JSON.parse(readFileSync(this.stateFile, 'utf8')); }
  save(s) { writeFileSync(this.stateFile, `${JSON.stringify(s, null, 2)}\n`); }
  edit(fn) { const s = this.state(); fn(s); this.save(s); }
  git(args, cwd = this.author) { return sh('git', args, { cwd }); }
  repo(host, c) { return `${host}/${this.ns}/${c.image}`; }

  write(rel, text) {
    const p = join(this.author, rel);
    mkdirSync(dirname(p), { recursive: true });
    writeFileSync(p, text);
  }

  commit(message, files = {}) {
    for (const [rel, text] of Object.entries(files)) this.write(rel, text);
    this.git(['add', '-A']);
    this.git(['commit', '-q', '--allow-empty', '-m', message]);
    return this.git(['rev-parse', 'HEAD']);
  }

  // main at v3.1.1 (tagged), and dev-dashboard with the v4 work and a
  // CHANGELOG section for 4.0.0; the v3.1.1 images on both registries.
  async base({ changelogExtra = '' } = {}) {
    sh('git', ['clone', '-q', this.origin, this.author]);
    this.git(['config', 'user.name', 'hhftechnology']);
    this.git(['config', 'user.email', 'discourse@hhf.technology']);
    this.git(['checkout', '-q', '-b', 'main']);
    this.v3 = this.commit('chore(release): v3.1.1', {
      'CHANGELOG.md': '# Changelog\n\n## [3.1.1] - 2026-04-14\n\n### Fixed\n\n- The v3 line.\n',
      'README.md': '# Traefik Log Dashboard\n',
    });
    this.git(['tag', 'v3.1.1']);
    this.git(['push', '-q', 'origin', 'main', 'v3.1.1']);
    this.git(['checkout', '-q', '-b', 'dev-dashboard']);
    const tree = Object.fromEntries(FILES.map((f) => [f, readFileSync(join(ROOT, f), 'utf8')]));
    delete tree['CHANGELOG.md'];
    this.commit('feat(server)!: replace the v3 dashboard server\n\nBREAKING CHANGE: a v4 dashboard refuses v3 agents.', tree);
    this.commit('fix(agent): keep the log position on restart\n\nAdapted from #123 by @rehearsal-contributor');
    const changelog = readFileSync(join(ROOT, 'CHANGELOG.md'), 'utf8')
      .replace('## [Unreleased]', `## [4.0.0] - 2026-12-30\n\n### Rehearsal\n\n- Thanks to @rehearsal-reviewer; \`@types/node\` stays as code; mail ops@example.invalid.${changelogExtra}`);
    check(changelog.includes('## [4.0.0]'), 'the CHANGELOG fixture has no [Unreleased] section to rename');
    this.commit('docs(repo): name the 4.0.0 release in the changelog', { 'CHANGELOG.md': changelog });
    this.git(['push', '-q', 'origin', 'dev-dashboard']);
    this.seedV3();
  }

  // The published v3.1.1 pair as 3.1.1 and latest (as on Docker Hub; there
  // is no v-prefixed or stable v3 tag), copied by digest from the local seed.
  seedV3() {
    for (const host of REGISTRIES) {
      for (const c of COMPONENTS) {
        const repo = this.repo(host, c);
        sh(REAL_DOCKER, ['buildx', 'imagetools', 'create', '-t', `${repo}:${V3.tag}`, '-t', `${repo}:latest`, `${SEED}/${c.image}@${V3[c.name]}`]);
      }
    }
  }

  // What the dev build of a dev-dashboard commit leaves behind: the two
  // candidates on both registries and the run's artifacts.
  async devRun(source, opts = {}) {
    const version = opts.version ?? JSON.parse(sh('node', [join(ROOT, 'scripts/print-version.mjs'), source], { cwd: this.author })).version;
    const built = opts.builtAs ?? version;
    const dir = join(this.dir, `artifacts-${source.slice(0, 12)}`);
    rmSync(dir, { recursive: true, force: true });
    const digests = {};
    for (const c of COMPONENTS) {
      const platforms = opts.platforms?.[c.name] ?? PLATFORMS;
      const seed = `${this.name}-${c.name}-${source}`;
      for (const host of REGISTRIES) {
        digests[c.name] = await pushCandidate(host, `${this.ns}/${c.image}`, `dev-${source.slice(0, 7)}`, seed, platforms);
      }
      if (!(opts.skipDigest ?? []).includes(c.name)) {
        mkdirSync(join(dir, `digest-${c.name}`), { recursive: true });
        const line = opts.digestLine?.[c.name] ?? `${c.name} ${digests[c.name]} ${built}`;
        writeFileSync(join(dir, `digest-${c.name}`, `${c.name}.digest`), `${line}\n`);
      }
      mkdirSync(join(dir, `scan-${c.name}`), { recursive: true });
      for (const p of PLATFORMS) {
        const arch = p.split('/').slice(1).join('');
        writeFileSync(join(dir, `scan-${c.name}`, `${c.name}-${arch}.json`), JSON.stringify({ SchemaVersion: 2, ArtifactName: `${c.image}@${digests[c.name]}`, Results: [] }));
      }
    }
    const cli = join(dir, 'cli-dist');
    mkdirSync(cli, { recursive: true });
    const sums = [];
    for (const t of CLI_TARGETS) {
      const name = `traefik-log-dashboard-cli-${built}-${t}`;
      const body = `rehearsal CLI ${name} ${source}\n`;
      writeFileSync(join(cli, name), body);
      sums.push([name, `${sha256(body)}  ${name}`]);
    }
    writeFileSync(join(cli, 'SHA256SUMS'), `${sums.sort((a, b) => (a[0] < b[0] ? -1 : 1)).map((x) => x[1]).join('\n')}\n`);
    const runId = 900000 + Math.floor(Math.random() * 99999);
    this.edit((s) => s.runs.push({
      databaseId: runId, workflow: 'main.yml', branch: 'dev-dashboard', headSha: source, event: 'push', conclusion: 'success', artifactsDir: dir,
    }));
    this.candidates[source] = digests;
    return { version, digests, runId };
  }

  // Merges dev-dashboard into main as the pull request merge button does
  // (a merge commit, main's head first) and pushes it.
  mergeDev({ message = 'Merge pull request #400 from hhftechnology/dev-dashboard' } = {}) {
    this.git(['checkout', '-q', 'main']);
    this.git(['pull', '-q', '--ff-only', 'origin', 'main']);
    const before = this.git(['rev-parse', 'HEAD']);
    this.git(['fetch', '-q', 'origin']);
    this.git(['merge', '-q', '--no-ff', '-m', message, 'origin/dev-dashboard']);
    const merge = this.git(['rev-parse', 'HEAD']);
    this.git(['push', '-q', 'origin', 'main']);
    return { before, merge, source: this.git(['rev-parse', 'HEAD^2']) };
  }

  // Runs scripts/release.mjs from a fresh checkout of the pushed commit, as
  // the release job does (full history, then node scripts/release.mjs).
  release(push, { env = {}, faults = {}, event = {}, lock = null, label = '' } = {}) {
    const n = ++this.runCount;
    const tag = `run-${n}${label ? `-${label}` : ''}`;
    const ws = join(this.dir, `ws-${n}`);
    sh('git', ['clone', '-q', this.origin, ws]);
    sh('git', ['checkout', '-q', '--detach', push.merge], { cwd: ws });
    const eventFile = join(this.dir, `event-${n}.json`);
    writeFileSync(eventFile, JSON.stringify({ forced: false, deleted: false, before: push.before, after: push.merge, ...event }));
    const faultsFile = join(this.dir, `faults-${n}.json`);
    writeFileSync(faultsFile, JSON.stringify(faults));
    const logs = { gh: join(this.out, `${tag}.gh.jsonl`), docker: join(this.out, `${tag}.docker.jsonl`) };
    for (const f of Object.values(logs)) writeFileSync(f, '');
    const journalFile = join(this.dir, `journal-${n}.txt`);
    const fullEnv = {
      PATH: [join(HERE, 'bin'), GIT_CLIFF_DIR, process.env.PATH].filter(Boolean).join(':'),
      HOME: process.env.HOME,
      // Nothing but the local registries is reachable from the release process.
      HTTPS_PROXY: 'http://127.0.0.1:9', HTTP_PROXY: 'http://127.0.0.1:9', https_proxy: 'http://127.0.0.1:9', http_proxy: 'http://127.0.0.1:9',
      NO_PROXY: 'localhost,127.0.0.1', no_proxy: 'localhost,127.0.0.1',
      DOCKER_CONFIG: process.env.DOCKER_CONFIG ?? join(process.env.HOME, '.docker'),
      GITHUB_ACTIONS: 'false', GITHUB_EVENT_NAME: 'push', GITHUB_REF: 'refs/heads/main', GITHUB_REPOSITORY: REPOSITORY,
      GITHUB_SHA: push.merge, BEFORE_SHA: push.before, GITHUB_EVENT_PATH: eventFile,
      GITHUB_STEP_SUMMARY: join(this.out, `${tag}.summary.md`), RELEASE_JOURNAL: journalFile,
      PROMOTE_IMAGES: 'true', RELEASE_ALLOW_MAJOR: '4', RELEASE_CONFIG: join(this.dir, 'config.json'),
      FAKE_GH_STATE: this.stateFile, FAKE_GH_LOG: logs.gh, REHEARSE_DOCKER_LOG: logs.docker, REHEARSE_FAULTS: faultsFile,
      REHEARSE_REAL_DOCKER: REAL_DOCKER, REHEARSE_REGISTRIES: REGISTRIES.join(','),
      ...env,
    };
    for (const [k, v] of Object.entries(fullEnv)) if (v === undefined) delete fullEnv[k];
    // The release job's concurrency group, when asked for: one run at a time.
    const [file, args] = lock ? ['flock', [lock, 'node', 'scripts/release.mjs']] : ['node', ['scripts/release.mjs']];
    return new Promise((done) => {
      const child = spawn(file, args, { cwd: ws, env: fullEnv, stdio: ['ignore', 'pipe', 'pipe'] });
      let output = '';
      child.stdout.on('data', (d) => { output += d; });
      child.stderr.on('data', (d) => { output += d; });
      child.on('close', (status, signal) => {
        writeFileSync(join(this.out, `${tag}.log`), output);
        const read = (f) => readFileSync(f, 'utf8').split('\n').filter(Boolean).map((l) => JSON.parse(l));
        const gh = read(logs.gh);
        const docker = read(logs.docker);
        // flock reports a killed child as exit 137.
        const killed = signal === 'SIGKILL' || docker.some((d) => /killAfterCreate/.test(d.message ?? ''));
        const r = {
          n, tag, status: killed ? 'killed' : status, output: output.trim(), gh, docker,
          creates: docker.filter((d) => d.wrote).length,
          ghWrites: gh.filter((g) => g.wrote).length,
          blocked: [...gh, ...docker].filter((x) => x.blocked || x.result === 'blocked'),
          journal: existsSync(journalFile) ? readFileSync(journalFile, 'utf8') : null,
        };
        r.writes = r.creates + r.ghWrites;
        done(r);
      });
    });
  }

  releaseOf(version) { return this.state().releases.find((r) => r.tag_name === version); }
  assetPath(version, name = '') { return join(this.state().assetsRoot, String(this.releaseOf(version).id), name); }
  assets(version) {
    const dir = this.assetPath(version);
    return existsSync(dir) ? readdirSync(dir).sort() : [];
  }
  asset(version, name) { return readFileSync(this.assetPath(version, name), 'utf8'); }

  // Every listed tag of the case's repositories, on both registries.
  async tags(names) {
    const out = {};
    for (const host of REGISTRIES) {
      for (const c of COMPONENTS) {
        for (const t of names) out[`${this.repo(host, c)}:${t}`] = await tagDigest(host, `${this.ns}/${c.image}`, t);
      }
    }
    return out;
  }

  // The registry state as evidence: each tag's digest, and its raw index.
  async snapshot(names) {
    const state = await this.tags(names);
    const raw = join(this.out, 'registry-raw');
    mkdirSync(raw, { recursive: true });
    for (const [ref, digest] of Object.entries(state)) {
      if (digest) writeFileSync(join(raw, `${ref.replace(/[/:]/g, '_')}.json`), `${sh(REAL_DOCKER, ['buildx', 'imagetools', 'inspect', '--raw', ref])}\n`);
    }
    writeFileSync(join(this.out, 'registry-state.json'), `${JSON.stringify(state, null, 2)}\n`);
    return state;
  }

  platformsOf(ref) {
    const index = JSON.parse(sh(REAL_DOCKER, ['buildx', 'imagetools', 'inspect', '--raw', ref]));
    return Object.fromEntries(index.manifests.filter((m) => m.annotations?.['vnd.docker.reference.type'] !== 'attestation-manifest')
      .map((m) => [[m.platform.os, m.platform.architecture, m.platform.variant].filter(Boolean).join('/'), m.digest]));
  }

  // The references of a release (by default 3 aliases x 2 images x 2
  // registries) must hold the candidate indexes of source, with the same
  // platform images.
  async assertPromoted(version, source, aliases = [version, 'stable', 'latest']) {
    const want = this.candidates[source];
    const got = await this.tags(aliases);
    for (const host of REGISTRIES) {
      for (const c of COMPONENTS) {
        const dev = this.platformsOf(`${this.repo(host, c)}@${want[c.name]}`);
        check(Object.keys(dev).length === 3, `${c.name} candidate does not list 3 platforms`);
        for (const a of aliases) {
          const ref = `${this.repo(host, c)}:${a}`;
          check(got[ref] === want[c.name], `${ref} is ${got[ref]}, not ${want[c.name]}`);
          check(JSON.stringify(this.platformsOf(ref)) === JSON.stringify(dev), `${ref} platform images differ from the candidate's`);
        }
      }
    }
    return Object.keys(got).length;
  }

  // Puts every alias back to the digest the journal recorded before the
  // release, as T26.3's rollback does: the journal comes from the release,
  // a version tag is never moved or removed, and an alias that had no tag
  // before loses it.
  async restore(version) {
    const dir = join(this.dir, `restore-${version}`);
    rmSync(dir, { recursive: true, force: true });
    try {
      sh(join(HERE, 'bin/gh'), ['release', 'download', version, '--pattern', 'release-journal.txt', '--dir', dir],
        { env: { ...process.env, FAKE_GH_STATE: this.stateFile, FAKE_GH_LOG: join(this.out, 'restore.gh.jsonl') } });
    } catch (err) {
      throw new Assert(`restore: the ${version} release has no release-journal.txt (${String(err.stderr ?? err.message).trim()})`);
    }
    const entries = readFileSync(join(dir, 'release-journal.txt'), 'utf8').split('\n').filter((l) => l && !l.startsWith('#')).map((line) => {
      const [ref, was] = line.split(' ');
      const at = ref.lastIndexOf(':');
      const repoRef = ref.slice(0, at);
      const [host, ...rest] = repoRef.split('/');
      return { ref, was, repoRef, host, repo: rest.join('/'), alias: ref.slice(at + 1) };
    });
    const done = [];
    for (const e of entries) {
      if (e.alias === version) {
        done.push(`${e.ref} kept (a version tag is never moved)`);
      } else if (e.was === 'none') {
        await untag(e.host, e.repo, e.alias);
        done.push(`${e.ref} removed (no tag before ${version})`);
      } else {
        sh(REAL_DOCKER, ['buildx', 'imagetools', 'create', '-t', e.ref, `${e.repoRef}@${e.was}`]);
        done.push(`${e.ref} -> ${e.was}`);
      }
    }
    for (const e of entries.filter((x) => x.alias !== version)) {
      const now = await tagDigest(e.host, e.repo, e.alias);
      check((now ?? 'none') === e.was, `restore: ${e.ref} is ${now ?? 'none'}, not its journaled ${e.was}`);
    }
    writeFileSync(join(this.out, `restore-${version}.txt`), `${done.join('\n')}\n`);
    return done;
  }

  // Pulls each reference with the Docker engine, as a fresh install does,
  // and returns the digest each pulled image carries for its repository.
  pull(refs) {
    const got = {};
    for (const ref of refs) {
      sh(REAL_DOCKER, ['pull', '-q', ref]);
      const repo = ref.includes('@') ? ref.split('@')[0] : ref.slice(0, ref.lastIndexOf(':'));
      const repoDigests = JSON.parse(sh(REAL_DOCKER, ['image', 'inspect', '--format', '{{json .RepoDigests}}', ref]));
      got[ref] = repoDigests.find((d) => d.startsWith(`${repo}@`))?.split('@')[1] ?? null;
    }
    return got;
  }
}

// The checks every run gets: its exit, its message and how many writes it
// made, and that no call was refused by the network guards.
function expectRun(r, e) {
  if (e.status !== undefined) check(r.status === e.status, `run ${r.n}: exit ${r.status}, expected ${e.status}\n${r.output.slice(-800)}`);
  if (e.message) check(new RegExp(e.message).test(r.output), `run ${r.n}: output does not match /${e.message}/\n${r.output.slice(-800)}`);
  if (e.writes !== undefined) check(r.writes === e.writes, `run ${r.n}: ${r.writes} writes, expected ${e.writes}`);
  if (e.creates !== undefined) check(r.creates === e.creates, `run ${r.n}: ${r.creates} tag writes, expected ${e.creates}`);
  check(!r.blocked.length, `run ${r.n}: ${r.blocked.length} calls were refused by the network guards: ${JSON.stringify(r.blocked[0])}`);
}

async function standard(w, opts = {}) {
  await w.base(opts);
  const source = w.git(['rev-parse', 'origin/dev-dashboard']);
  const dev = await w.devRun(source, opts.dev);
  const push = w.mergeDev();
  check(push.source === source, 'the merge does not merge the dev head');
  return { ...push, dev };
}

const caseFile = (id) => JSON.parse(readFileSync(join(HERE, 'cases', `${id}.json`), 'utf8'));
const expected = (id, i) => caseFile(id).runs[i];

// v4.0.1 on top of a published v4.0.0: a fix on dev-dashboard, its dev
// build (which now sees the v4.0.0 tag) and the merge.
async function nextPatch(w) {
  w.git(['checkout', '-q', 'dev-dashboard']);
  w.git(['pull', '-q', '--ff-only', 'origin', 'dev-dashboard']);
  w.git(['fetch', '-q', '--tags', 'origin']);
  const changelog = readFileSync(join(w.author, 'CHANGELOG.md'), 'utf8')
    .replace('## [4.0.0]', '## [4.0.1] - 2026-12-31\n\n### Fixed\n\n- The rehearsal patch.\n\n## [4.0.0]');
  w.commit('fix(agent): retry the first read of a rotated file', { 'CHANGELOG.md': changelog });
  w.git(['push', '-q', 'origin', 'dev-dashboard']);
  const source = w.git(['rev-parse', 'HEAD']);
  const dev = await w.devRun(source);
  check(dev.version === 'v4.0.1', `the patch builds as ${dev.version}, not v4.0.1`);
  return { ...w.mergeDev({ message: 'Merge pull request #401 from hhftechnology/dev-dashboard' }), dev };
}

const CASES = {
  async R01(w) {
    // main already holds v4 (the release script runs from main's checkout).
    const push = await standard(w);
    expectRun(await w.release(push, { label: 'v4.0.0' }), expected('R01', 0));
    const results = [];
    // a) a commit pushed to main directly
    w.git(['checkout', '-q', 'main']);
    w.git(['pull', '-q', '--ff-only', 'origin', 'main']);
    let before = w.git(['rev-parse', 'HEAD']);
    let merge = w.commit('docs(repo): fix a typo in the readme', { 'README.md': `${readFileSync(join(w.author, 'README.md'), 'utf8')}\nTypo fixed.\n` });
    w.git(['push', '-q', 'origin', 'main']);
    const ra = await w.release({ before, merge }, { label: 'direct-commit' });
    expectRun(ra, expected('R01', 1));
    results.push(`a commit on main: ${lastLine(ra)}`);
    // b) a merge of a branch other than dev-dashboard
    w.git(['checkout', '-q', '-b', 'hotfix/readme']);
    w.commit('docs(repo): a second readme fix', { 'NOTICE.txt': 'hotfix\n' });
    w.git(['checkout', '-q', 'main']);
    before = w.git(['rev-parse', 'HEAD']);
    w.git(['merge', '-q', '--no-ff', '-m', 'Merge pull request #402 from hhftechnology/hotfix/readme', 'hotfix/readme']);
    merge = w.git(['rev-parse', 'HEAD']);
    w.git(['push', '-q', 'origin', 'main']);
    const rb = await w.release({ before, merge }, { label: 'other-branch-merge' });
    expectRun(rb, expected('R01', 1));
    results.push(`a merge of another branch: ${lastLine(rb)}`);
    for (const r of [ra, rb]) check(!r.gh.some((g) => g.args[0] === 'release') && !r.docker.length, 'an unrelated push made a release or docker call');
    check(w.state().releases.length === 1, 'an unrelated push made a release');
    return results.join('\n');
  },

  async R02(w) {
    const push = await standard(w, { dev: { skipDigest: ['agent'] } });
    const r = await w.release(push);
    expectRun(r, expected('R02', 0));
    return lastLine(r);
  },

  async R03(w) {
    const push = await standard(w);
    // dev-dashboard moves on after the merge, and its new head has a build too.
    w.git(['checkout', '-q', 'dev-dashboard']);
    w.commit('fix(ui): a change that merged after the release merge', { 'README.md': '# Traefik Log Dashboard\n\nLater.\n' });
    w.git(['push', '-q', 'origin', 'dev-dashboard']);
    const later = w.git(['rev-parse', 'HEAD']);
    await w.devRun(later, { version: 'v4.0.0' });
    const r = await w.release(push);
    expectRun(r, expected('R03', 0));
    const manifest = JSON.parse(w.asset('v4.0.0', 'release.json'));
    check(manifest.revision === push.source, `release.json revision ${manifest.revision} is not the merge's second parent ${push.source}`);
    for (const c of COMPONENTS) check(manifest.images[c.name].digest === w.candidates[push.source][c.name], `${c.name} is not the merged commit's candidate`);
    await w.assertPromoted('v4.0.0', push.source);
    return `released ${push.source.slice(0, 12)} (the merge's second parent), not the moved head ${later.slice(0, 12)}`;
  },

  async R04(w) {
    const results = [];
    const push = await standard(w);
    // a) a version tag on a commit outside main's history
    w.git(['checkout', '-q', '--detach', w.v3]);
    const stray = w.commit('chore(repo): a stray commit');
    w.git(['tag', 'v4.0.0', stray]);
    w.git(['push', '-q', 'origin', 'v4.0.0']);
    const ra = await w.release(push, { label: 'tag-elsewhere' });
    expectRun(ra, expected('R04', 0));
    results.push(`tag on a commit outside main: ${lastLine(ra)}`);
    w.git(['push', '-q', 'origin', ':refs/tags/v4.0.0']);
    w.git(['tag', '-d', 'v4.0.0']);
    // b) a draft named v4.0.0 for another merge
    w.edit((s) => s.releases.push({ id: s.nextId++, tag_name: 'v4.0.0', draft: true, target_commitish: w.v3, name: 'other', body: '<!-- hhf-dev-merge 1111111111111111111111111111111111111111 -->' }));
    const rb = await w.release(push, { label: 'draft-elsewhere' });
    expectRun(rb, expected('R04', 1));
    results.push(`draft for another merge: ${lastLine(rb)}`);
    w.edit((s) => { s.releases = []; });
    // c) the v4.0.0 image tag already points to another index
    const c = COMPONENTS[1];
    sh(REAL_DOCKER, ['buildx', 'imagetools', 'create', '-t', `${w.repo(REGISTRIES[1], c)}:v4.0.0`, `${w.repo(REGISTRIES[1], c)}@${V3.dashboard}`]);
    const rc = await w.release(push, { label: 'image-tag-elsewhere' });
    expectRun(rc, expected('R04', 2));
    results.push(`image tag on another index: ${lastLine(rc)}`);
    // d) a version tag on an older commit of this merge's history: it becomes
    // the latest release, so the version moves on and the candidate (built
    // as v4.0.0) no longer matches.
    const w2 = new World('R04', '-ancestor');
    const push2 = await standard(w2);
    w2.git(['tag', 'v4.0.0', w2.git(['rev-parse', 'origin/dev-dashboard~2'])]);
    w2.git(['push', '-q', 'origin', 'v4.0.0']);
    const rd = await w2.release(push2, { label: 'tag-on-ancestor' });
    expectRun(rd, expected('R04', 3));
    results.push(`tag on an older commit: ${lastLine(rd)}`);
    return results.join('\n');
  },

  async R05(w) {
    const push = await standard(w);
    w.edit((s) => { s.faults.uploadFailAfter = 3; });
    const r1 = await w.release(push, { label: 'upload-cut' });
    expectRun(r1, expected('R05', 0));
    check(w.releaseOf('v4.0.0')?.draft && w.assets('v4.0.0').length === 3, `after the cut the draft holds ${w.assets('v4.0.0').length} files, expected 3`);
    const r2 = await w.release(push, { label: 'rerun' });
    expectRun(r2, expected('R05', 1));
    const uploads = r2.gh.filter((g) => g.args[0] === 'release' && g.args[1] === 'upload');
    check(uploads.length && uploads.every((g) => g.args.includes('--clobber')), 'the rerun uploaded without --clobber');
    const names = w.assets('v4.0.0');
    check(names.length === 15, `${names.length} files after the rerun, expected 15`);
    const sums = Object.fromEntries(w.asset('v4.0.0', 'SHA256SUMS').trim().split('\n').map((l) => l.split(/\s+/).reverse()));
    for (const [name, sum] of Object.entries(sums)) check(sha256(w.asset('v4.0.0', name)) === sum, `${name} does not match SHA256SUMS`);
    await w.assertPromoted('v4.0.0', push.source);
    return 'the cut upload left 3 files in the draft and no tag moved; the rerun clobbered, completed the 15 files and published';
  },

  async R06(w) {
    const push = await standard(w, { dev: { platforms: { agent: ['linux/amd64', 'linux/arm64'] } } });
    const r = await w.release(push);
    expectRun(r, expected('R06', 0));
    return lastLine(r);
  },

  async R07(w) {
    const push = await standard(w);
    const lock = join(w.dir, 'release-main.lock');
    const [a, b] = await Promise.all([
      w.release(push, { lock, label: 'first' }),
      sleep(300).then(() => w.release(push, { lock, label: 'second' })),
    ]);
    const [won, waited] = a.writes ? [a, b] : [b, a];
    expectRun(won, expected('R07', 0));
    expectRun(waited, expected('R07', 1));
    check(w.state().releases.length === 1, `${w.state().releases.length} releases, expected 1`);
    await w.assertPromoted('v4.0.0', push.source);
    return `one release; the run that waited: ${lastLine(waited)}`;
  },

  async R08(w) {
    const push = await standard(w);
    expectRun(await w.release(push), expected('R08', 0));
    const r = await w.release(push, { label: 'rerun' });
    expectRun(r, expected('R08', 1));
    check(!r.docker.some((d) => d.args[2] === 'create'), 'the rerun called imagetools create');
    return lastLine(r);
  },

  async R09(w) {
    const push = await standard(w);
    const r1 = await w.release(push, { faults: { createFailHost: REGISTRIES[1] }, label: 'second-registry-fails' });
    expectRun(r1, expected('R09', 0));
    const mid = Object.values(await w.tags(['v4.0.0'])).filter(Boolean).length;
    check(mid === 1, `after the failure ${mid} v4.0.0 tags exist, expected 1 (first registry only)`);
    check(w.releaseOf('v4.0.0')?.draft === true, 'the release is not left as a draft');
    const r2 = await w.release(push, { label: 'rerun' });
    expectRun(r2, expected('R09', 1));
    await w.assertPromoted('v4.0.0', push.source);
    const all = await w.tags(['v4.0.0', 'stable', 'latest']);
    for (const c of COMPONENTS) {
      for (const a of ['v4.0.0', 'stable', 'latest']) {
        check(all[`${w.repo(REGISTRIES[0], c)}:${a}`] === all[`${w.repo(REGISTRIES[1], c)}:${a}`], `${c.image}:${a} differs between registries`);
      }
    }
    return 'stopped at the first write to the second registry, after one write to the first; the rerun finished and both registries hold the same 12 tags';
  },

  async R10(w) {
    const push = await standard(w);
    expectRun(await w.release(push), expected('R10', 0));
    const notes = w.releaseOf('v4.0.0').body;
    const pins = [...notes.matchAll(/^> - `([^`@]+)@(sha256:[0-9a-f]{64})` \((agent|dashboard), v3\.1\.1\)$/gm)];
    check(pins.length === 2, `the notes pin ${pins.length} v3.1.1 images, expected 2`);
    for (const [, repo, digest, comp] of pins) {
      const c = COMPONENTS.find((x) => x.name === comp);
      check(repo === w.repo(REGISTRIES[0], c), `pin ${repo} is not ${w.repo(REGISTRIES[0], c)}`);
      check(digest === V3[comp], `pin for ${comp} is ${digest}, not v3.1.1's ${V3[comp]}`);
    }
    const manifest = JSON.parse(w.asset('v4.0.0', 'release.json'));
    check(manifest.previous?.tag === 'v3.1.1' && manifest.previous.images.agent === V3.agent && manifest.previous.images.dashboard === V3.dashboard,
      'release.json does not record the v3.1.1 pair as previous');
    // Pinned by digest, the v3 pair still pulls from both registries after latest moved.
    const refs = REGISTRIES.flatMap((h) => COMPONENTS.map((c) => `${w.repo(h, c)}@${V3[c.name]}`));
    const pulled = w.pull(refs);
    for (const ref of refs) check(pulled[ref] === ref.split('@')[1], `${ref} pulled as ${pulled[ref]}`);
    const text = [
      '# Pinning text for v3.1.1 (T24.2 README, T26.3)', '',
      'Recorded by the T26.2 rehearsal from the v4.0.0 rehearsal notes and release.json. The digests are the published v3.1.1 image indexes on Docker Hub.', '',
      'To stay on v3.1.1 after `latest` and `stable` move to v4, pin both images by digest in `docker-compose.yml` before you pull again:', '',
      '```yaml', 'services:', '  traefik-agent:', `    image: hhftechnology/traefik-log-dashboard-agent:3.1.1@${V3.agent}`,
      '  traefik-dashboard:', `    image: hhftechnology/traefik-log-dashboard:3.1.1@${V3.dashboard}`, '```', '',
      'With both a tag and a digest, Docker pulls the digest; the tag is only there for people reading the file.', '',
      'As the v4.0.0 release notes print it (rehearsal registry names here; docker.io/hhftechnology on the real release):', '',
      ...notes.split('\n').filter((l) => l.startsWith('>')), '',
    ].join('\n');
    writeFileSync(join(w.out, 'pinning-text.md'), text);
    return 'the v3.1.1 pair is pinned by digest in the notes and release.json; both pins pull from both registries after latest moved';
  },

  async R11(w) {
    const push = await standard(w);
    const r = await w.release(push);
    expectRun(r, expected('R11', 0));
    const count = await w.assertPromoted('v4.0.0', push.source);
    check(count === 12, `${count} references, expected 12`);
    const journal = w.asset('v4.0.0', 'release-journal.txt');
    for (const host of REGISTRIES) {
      for (const c of COMPONENTS) {
        check(journal.includes(`${w.repo(host, c)}:latest ${V3[c.name]}`), `the journal does not record ${c.image} latest as v3.1.1 on ${host}`);
        check(journal.includes(`${w.repo(host, c)}:stable none`), `the journal does not record no stable tag for ${c.image} on ${host}`);
        check(journal.includes(`${w.repo(host, c)}:v4.0.0 none`), `the journal does not record no v4.0.0 tag for ${c.image} on ${host}`);
      }
    }
    const rel = w.releaseOf('v4.0.0');
    check(!rel.draft && w.state().latest === 'v4.0.0', 'v4.0.0 is not published as the latest release');
    check(sh('git', ['--git-dir', w.origin, 'rev-parse', 'v4.0.0^{commit}']) === push.merge, 'the v4.0.0 tag is not on the merge');
    const names = w.assets('v4.0.0');
    check(names.length === 15, `${names.length} release files, expected 15: ${names.join(', ')}`);
    copyFileSync(w.assetPath('v4.0.0', 'release.json'), join(w.out, 'release.json'));
    copyFileSync(w.assetPath('v4.0.0', 'release-journal.txt'), join(w.out, 'release-journal.txt'));
    writeFileSync(join(w.out, 'notes.md'), rel.body);
    // The extras checked on the published notes: @ is inert, code spans and
    // mail addresses are kept, and the notes fit GitHub's limit.
    check(rel.body.includes('＠rehearsal-reviewer') && !/(^|[^\w@＠])@rehearsal-reviewer/.test(rel.body), 'an @mention from the changelog is not inert');
    check(rel.body.includes('＠rehearsal-contributor') && !/(^|[^\w@＠])@rehearsal-contributor/.test(rel.body), 'the credit @mention is not inert');
    check(rel.body.includes('`@types/node`') && rel.body.includes('ops@example.invalid'), 'a code span or mail address was changed');
    check(rel.body.length <= 125000, `the notes are ${rel.body.length} characters`);
    await w.snapshot(['3.1.1', 'v4.0.0', 'stable', 'latest']);
    return `12 references verified with every platform image, ${names.length} files, notes ${rel.body.length} characters; previous latest (v3.1.1) journaled`;
  },

  async R12(w) {
    const push = await standard(w);
    expectRun(await w.release(push), expected('R12', 0));
    const v400 = w.candidates[push.source];
    const patch = await nextPatch(w);
    const r = await w.release(patch, { label: 'v4.0.1' });
    expectRun(r, expected('R12', 1));
    await w.assertPromoted('v4.0.1', patch.source);
    await w.assertPromoted('v4.0.0', push.source, ['v4.0.0']);
    const manifest = JSON.parse(w.asset('v4.0.1', 'release.json'));
    check(manifest.previous?.tag === 'v4.0.0' && manifest.previous.images.agent === v400.agent, 'v4.0.1 release.json does not record v4.0.0 as previous');
    check(!w.releaseOf('v4.0.1').body.includes('[!IMPORTANT]'), 'a patch release carries the major-release notice');
    const journal = w.asset('v4.0.1', 'release-journal.txt');
    check(journal.includes(`${w.repo(REGISTRIES[0], COMPONENTS[0])}:latest ${v400.agent}`), 'the v4.0.1 journal does not record latest as v4.0.0');
    // A mixed install pinned by digest: the v3.1.1 agent with the v4.0.0 dashboard.
    const compose = join(w.dir, 'mixed-compose.yml');
    const refs = [`${w.repo(REGISTRIES[0], COMPONENTS[0])}@${V3.agent}`, `${w.repo(REGISTRIES[0], COMPONENTS[1])}@${v400.dashboard}`];
    writeFileSync(compose, `services:\n  traefik-agent:\n    image: ${refs[0]}\n  traefik-dashboard:\n    image: ${refs[1]}\n`);
    sh(REAL_DOCKER, ['compose', '-f', compose, 'pull', '-q']);
    const pulled = w.pull(refs);
    for (const ref of refs) check(pulled[ref] === ref.split('@')[1], `${ref} pulled as ${pulled[ref]}`);
    copyFileSync(compose, join(w.out, 'mixed-compose.yml'));
    await w.snapshot(['3.1.1', 'v4.0.0', 'v4.0.1', 'stable', 'latest']);
    return 'latest and stable moved to v4.0.1 and v4.0.0 stayed; a v3.1.1 agent with the v4.0.0 dashboard pinned by digest still pulls';
  },

  async R13() {
    const lines = [];
    const noJournal = process.env.REHEARSE_NO_JOURNAL === '1';
    const steps = noJournal ? [6] : (process.env.REHEARSE_R13_STEPS ?? '1,2,3,4,5,6,7,8,9,10,11,12').split(',').map(Number);
    for (const k of steps) {
      const wk = new World('R13', `-after-${k}`);
      const push = await standard(wk);
      // Test flag for the reproduce-first check: the fake GitHub accepts the
      // journal upload but keeps nothing.
      if (noJournal) wk.edit((s) => { s.faults.dropJournal = true; });
      const r1 = await wk.release(push, { faults: { killAfterCreate: k }, label: `killed-after-${k}` });
      expectRun(r1, { ...expected('R13', 0), creates: k });
      const want = Object.values(wk.candidates[push.source]);
      const moved = Object.values(await wk.tags(['v4.0.0', 'stable', 'latest'])).filter((d) => want.includes(d)).length;
      check(moved === k, `after the kill ${moved} tags hold the release, expected ${k}`);
      check(wk.releaseOf('v4.0.0')?.draft, 'no draft after the kill');
      if (noJournal) {
        await wk.restore('v4.0.0');
        throw new Assert('restore succeeded without a journal');
      }
      const r2 = await wk.release(push, { label: `resume-after-${k}` });
      expectRun(r2, { ...expected('R13', 1), creates: 12 - k });
      await wk.assertPromoted('v4.0.0', push.source);
      const restored = await wk.restore('v4.0.0');
      lines.push(`killed after write ${k}: the rerun made ${12 - k} writes and published; the restore put ${restored.filter((x) => !x.includes('kept')).length} aliases back`);
    }
    // An older run cannot overwrite: v4.0.1 is released, then the v4.0.0 job runs again.
    const w2 = new World('R13', '-older-run');
    const push = await standard(w2);
    expectRun(await w2.release(push), expected('R13', 1));
    const patch = await nextPatch(w2);
    expectRun(await w2.release(patch, { label: 'v4.0.1' }), expected('R13', 1));
    const before = await w2.tags(['v4.0.0', 'stable', 'latest']);
    const old = await w2.release(push, { label: 'old-v4.0.0-rerun' });
    expectRun(old, expected('R13', 2));
    check(JSON.stringify(before) === JSON.stringify(await w2.tags(['v4.0.0', 'stable', 'latest'])), 'the old run changed a tag');
    await w2.assertPromoted('v4.0.1', patch.source, ['stable', 'latest']);
    lines.push(`the v4.0.0 job run again after v4.0.1: ${lastLine(old)} (0 writes; stable and latest stay on v4.0.1)`);
    return lines.join('\n');
  },

  async R14(w) {
    const push = await standard(w);
    expectRun(await w.release(push), expected('R14', 0));
    const manifest = JSON.parse(w.asset('v4.0.0', 'release.json'));
    const schema = JSON.parse(readFileSync(join(ROOT, 'api/release/release-manifest.schema.json'), 'utf8'));
    const problems = validateManifest(schema, manifest);
    check(!problems.length, `release.json does not fit the schema: ${problems.join('; ')}`);
    const notes = w.releaseOf('v4.0.0').body;
    for (const c of COMPONENTS) {
      const img = manifest.images[c.name];
      check(img.digest === w.candidates[push.source][c.name], `release.json ${c.name} digest is not the candidate's`);
      check(notes.includes(`| \`${img.repositories[0]}\` | \`v4.0.0\` \`stable\` \`latest\` | \`${img.digest}\` |`), `the notes do not list ${c.name}'s digest`);
      for (const p of img.platforms) {
        for (const repo of img.repositories) check(w.platformsOf(`${repo}:v4.0.0`)[p.platform] === p.digest, `${repo}:v4.0.0 ${p.platform} differs from release.json`);
      }
    }
    const sums = Object.fromEntries(w.asset('v4.0.0', 'SHA256SUMS').trim().split('\n').map((l) => l.split(/\s+/).reverse()));
    for (const [name, sum] of Object.entries(manifest.cli.files)) {
      check(sums[name] === sum && sha256(w.asset('v4.0.0', name)) === sum, `${name} does not match release.json`);
    }
    const results = ['release.json fits the schema and matches the notes, the registries (every platform) and the CLI files'];
    // The update checker (T23.2) reads this release through a local stand-in
    // for GitHub: server/internal/releases/rehearsal_test.go.
    const checker = join(w.out, 'update-checker');
    mkdirSync(checker, { recursive: true });
    copyFileSync(w.assetPath('v4.0.0', 'release.json'), join(checker, 'release.json'));
    const rel = w.releaseOf('v4.0.0');
    writeFileSync(join(checker, 'github-release.json'), `${JSON.stringify({ tag_name: rel.tag_name, draft: rel.draft, prerelease: false, published_at: rel.published_at }, null, 2)}\n`);
    writeFileSync(join(checker, 'traefik-latest.json'), `${JSON.stringify({ tag_name: w.state().traefikLatest, draft: false, prerelease: false }, null, 2)}\n`);
    const goOut = sh('go', ['test', '-count=1', '-run', '^TestRehearsalRelease$', '-v', './internal/releases/'],
      { cwd: join(ROOT, 'server'), env: { ...process.env, TLD_REHEARSAL_RELEASE_DIR: checker } });
    writeFileSync(join(checker, 'go-test.txt'), `${goOut}\n`);
    check(/--- PASS: TestRehearsalRelease/.test(goOut) && existsSync(join(checker, 'status.json')), `the update checker test did not pass:\n${goOut}`);
    const status = JSON.parse(readFileSync(join(checker, 'status.json'), 'utf8'));
    results.push(`update checker: a v3.1.1 install sees ${status.Latest.Version} (update available, not below minimum safe) with the release.json digests`);
    // A fresh Compose install by tag pulls exactly the recorded digests.
    for (const host of REGISTRIES) {
      const port = host.split(':')[1];
      const compose = join(w.dir, `fresh-compose-${port}.yml`);
      const refs = COMPONENTS.map((c) => `${w.repo(host, c)}:v4.0.0`);
      writeFileSync(compose, `services:\n  traefik-agent:\n    image: ${refs[0]}\n  traefik-dashboard:\n    image: ${refs[1]}\n`);
      sh(REAL_DOCKER, ['compose', '-f', compose, 'pull', '-q']);
      const pulled = w.pull([...refs, ...COMPONENTS.map((c) => `${w.repo(host, c)}:latest`)]);
      for (const c of COMPONENTS) {
        for (const t of ['v4.0.0', 'latest']) {
          const ref = `${w.repo(host, c)}:${t}`;
          check(pulled[ref] === manifest.images[c.name].digest, `${ref} pulled ${pulled[ref]}, release.json says ${manifest.images[c.name].digest}`);
        }
      }
      copyFileSync(compose, join(w.out, `fresh-compose-${port}.yml`));
      results.push(`${host}: a fresh Compose pull of v4.0.0 and latest gets exactly the release.json digests`);
    }
    // Roll back to v3 from the journaled digests, then pull latest again.
    await w.restore('v4.0.0');
    for (const host of REGISTRIES) {
      const pulled = w.pull(COMPONENTS.map((c) => `${w.repo(host, c)}:latest`));
      for (const c of COMPONENTS) check(pulled[`${w.repo(host, c)}:latest`] === V3[c.name], `after the rollback ${c.image}:latest is not v3.1.1`);
    }
    results.push('rollback from the journal: latest pulls v3.1.1 again on both registries, stable is removed, v4.0.0 kept');
    await w.snapshot(['3.1.1', 'v4.0.0', 'stable', 'latest']);
    return results.join('\n');
  },

  // Extras from the brief.
  async X01(w) {
    const push = await standard(w);
    const r = await w.release(push, { event: { forced: true } });
    expectRun(r, expected('X01', 0));
    return lastLine(r);
  },
  async X02(w) {
    const push = await standard(w);
    w.edit((s) => s.releases.push({ id: s.nextId++, tag_name: 'v4.0.0', draft: true, target_commitish: w.v3, name: 'x', body: `<!-- hhf-dev-merge ${push.merge} -->\n` }));
    const r = await w.release(push);
    expectRun(r, expected('X02', 0));
    return lastLine(r);
  },
  async X03(w) {
    const push = await standard(w);
    w.edit((s) => s.releases.push({ id: s.nextId++, tag_name: 'v4.0.1', draft: true, target_commitish: push.merge, name: 'x', body: `<!-- hhf-dev-merge ${push.merge} -->\n` }));
    const r = await w.release(push, { label: 'draft-version' });
    expectRun(r, expected('X03', 0));
    const w2 = new World('X03', '-built-as');
    const push2 = await standard(w2, { dev: { builtAs: 'v4.0.1' } });
    const r2 = await w2.release(push2, { label: 'built-as' });
    expectRun(r2, expected('X03', 1));
    return `${lastLine(r)}\n${lastLine(r2)}`;
  },
  async X04(w) {
    await w.base();
    w.git(['checkout', '-q', 'main']);
    w.commit('docs(repo): a change made on main only', { 'NOTICE.txt': 'main only\n' });
    w.git(['push', '-q', 'origin', 'main']);
    await w.devRun(w.git(['rev-parse', 'origin/dev-dashboard']));
    const r = await w.release(w.mergeDev());
    expectRun(r, expected('X04', 0));
    return lastLine(r);
  },
  async X05(w) {
    const push = await standard(w, { dev: { digestLine: { dashboard: 'dashboard sha256:not-a-digest v4.0.0' } } });
    const r = await w.release(push);
    expectRun(r, expected('X05', 0));
    return lastLine(r);
  },
  async X06(w) {
    const push = await standard(w);
    const r = await w.release(push, { env: { RELEASE_ALLOW_MAJOR: undefined } });
    expectRun(r, expected('X06', 0));
    return lastLine(r);
  },
  async X07(w) {
    const push = await standard(w, { changelogExtra: `\n\n${GENERATOR_LINE}` });
    const r = await w.release(push);
    expectRun(r, expected('X07', 0));
    check(!r.output.includes(GENERATOR_LINE), 'the attribution check printed the text it checked');
    return lastLine(r);
  },
  async X08(w) {
    const push = await standard(w);
    // main moves on before the release job checks it out.
    w.git(['checkout', '-q', 'main']);
    w.commit('docs(repo): pushed right after the merge', { 'NOTICE.txt': 'later\n' });
    w.git(['push', '-q', 'origin', 'main']);
    const r = await w.release(push);
    expectRun(r, expected('X08', 0));
    return lastLine(r);
  },
  async X09(w) {
    const push = await standard(w);
    const r = await w.release(push, { env: { GITHUB_REPOSITORY: 'hhftechnology/traefik-log-dashboard' } });
    expectRun(r, expected('X09', 0));
    check(!r.gh.length && !r.docker.length, 'a run named as the production repository made a call');
    return lastLine(r);
  },
  async X10(w) {
    const push = await standard(w);
    const r = await w.release(push, { faults: { createFailAt: 7 }, label: 'seventh-write-fails' });
    expectRun(r, expected('X10', 0));
    w.edit((s) => { s.faults.publishFail = true; });
    const r2 = await w.release(push, { label: 'publish-fails' });
    expectRun(r2, expected('X10', 1));
    check(w.releaseOf('v4.0.0').draft, 'the release was published although publishing failed');
    const r3 = await w.release(push, { label: 'rerun' });
    expectRun(r3, expected('X10', 2));
    await w.assertPromoted('v4.0.0', push.source);
    return 'a failed tag write and a failed publish each stop; the third run publishes with no tag write';
  },
  async X11(w) {
    // A release killed half way, then the next dev-dashboard merge lands on
    // main before anyone runs the job again.
    const push = await standard(w);
    const r1 = await w.release(push, { faults: { killAfterCreate: 5 }, label: 'killed-after-5' });
    expectRun(r1, expected('X11', 0));
    w.git(['checkout', '-q', 'dev-dashboard']);
    w.git(['pull', '-q', '--ff-only', 'origin', 'dev-dashboard']);
    w.commit('fix(agent): a fix merged after the interrupted release', { 'NOTICE.txt': 'next\n' });
    w.git(['push', '-q', 'origin', 'dev-dashboard']);
    const next = w.git(['rev-parse', 'HEAD']);
    await w.devRun(next);
    const push2 = w.mergeDev({ message: 'Merge pull request #403 from hhftechnology/dev-dashboard' });
    const r2 = await w.release(push, { label: 'rerun-old' });
    expectRun(r2, expected('X11', 1));
    const r3 = await w.release(push2, { label: 'next-merge' });
    expectRun(r3, expected('X11', 2));
    // The owner's recovery: put the aliases back from the draft's journal,
    // remove the half-written version tags, delete the old draft; then the
    // next merge's run releases.
    const done = await w.restore('v4.0.0');
    for (const host of REGISTRIES) for (const c of COMPONENTS) await untag(host, `${w.ns}/${c.image}`, 'v4.0.0');
    w.edit((s) => { s.releases = s.releases.filter((r) => !r.body.includes(push.merge)); });
    const r4 = await w.release(push2, { label: 'after-recovery' });
    expectRun(r4, expected('X11', 3));
    await w.assertPromoted('v4.0.0', push2.source);
    writeFileSync(join(w.out, 'recovery.txt'), `${[...done, ...REGISTRIES.flatMap((h) => COMPONENTS.map((c) => `${w.repo(h, c)}:v4.0.0 removed (written by the interrupted run)`)), 'old draft deleted'].join('\n')}\n`);
    return [lastLine(r2), lastLine(r3), 'after restoring from the old draft\'s journal, removing the half-written v4.0.0 tags and deleting the old draft, the next merge published v4.0.0'].join('\n');
  },
  async X12(w) {
    // The guards every case relies on, each tried once on purpose.
    const results = [];
    const env = (extra) => ({
      ...process.env, HTTPS_PROXY: 'http://127.0.0.1:9', https_proxy: 'http://127.0.0.1:9', NO_PROXY: 'localhost,127.0.0.1', no_proxy: 'localhost,127.0.0.1',
      REHEARSE_REAL_DOCKER: REAL_DOCKER, REHEARSE_REGISTRIES: REGISTRIES.join(','), REHEARSE_DOCKER_LOG: join(w.out, 'guards.docker.jsonl'),
      FAKE_GH_STATE: w.stateFile, FAKE_GH_LOG: join(w.out, 'guards.gh.jsonl'), ...extra,
    });
    const status = (file, args, extra = {}) => {
      try {
        execFileSync(file, args, { env: env(extra), stdio: 'pipe', timeout: 60000 });
        return 0;
      } catch (err) {
        return err.status;
      }
    };
    for (const ref of ['docker.io/hhftechnology/traefik-log-dashboard:latest', 'ghcr.io/hhftechnology/traefik-log-dashboard:latest', 'hhftechnology/traefik-log-dashboard:latest']) {
      const code = status(join(HERE, 'bin/docker'), ['buildx', 'imagetools', 'inspect', ref]);
      check(code === 3, `the rehearsal docker let ${ref} through (exit ${code})`);
      results.push(`docker: ${ref} refused`);
    }
    check(status(join(HERE, 'bin/docker'), ['push', `${REGISTRIES[0]}/x:y`]) === 3, 'the rehearsal docker let a push through');
    results.push('docker: anything but imagetools inspect/create refused');
    for (const repo of ['hhftechnology/traefik-log-dashboard', 'someone/else']) {
      const code = status(join(HERE, 'bin/gh'), ['api', '--paginate', '--slurp', `repos/${repo}/releases?per_page=100`]);
      check(code === 3, `the fake gh served ${repo} (exit ${code})`);
      results.push(`gh: ${repo} refused`);
    }
    const code = status(REAL_DOCKER, ['buildx', 'imagetools', 'inspect', `docker.io/hhftechnology/traefik-log-dashboard@${V3.dashboard}`]);
    check(code !== 0, 'Docker Hub was reachable through the release process proxy setting');
    results.push('the release process proxy setting: Docker Hub unreachable, the local registries reachable');
    check(status(REAL_DOCKER, ['buildx', 'imagetools', 'inspect', `${SEED}/traefik-log-dashboard@${V3.dashboard}`]) === 0, 'the local seed was not reachable');
    return results.join('\n');
  },
};

async function seed() {
  for (const c of COMPONENTS) {
    const target = `${SEED}/${c.image}:${V3.tag}`;
    if ((await tagDigest(REGISTRIES[0], `seed/${c.image}`, V3.tag)) === V3[c.name]) {
      console.log(`seed: ${target} already holds ${V3[c.name]}`);
      continue;
    }
    // The only read from Docker Hub, by digest; the release cases never reach it.
    sh(REAL_DOCKER, ['buildx', 'imagetools', 'create', '-t', target, `docker.io/hhftechnology/${c.image}@${V3[c.name]}`], { stdio: ['ignore', 'inherit', 'inherit'] });
    check((await tagDigest(REGISTRIES[0], `seed/${c.image}`, V3.tag)) === V3[c.name], `${target} does not hold ${V3[c.name]}`);
    console.log(`seed: ${target} -> ${V3[c.name]}`);
  }
}

async function main() {
  const args = process.argv.slice(2);
  const ids = readdirSync(join(HERE, 'cases')).filter((f) => f.endsWith('.json')).map((f) => f.replace(/\.json$/, '')).sort();
  if (args[0] === 'list') {
    for (const id of ids) console.log(`${id}  ${caseFile(id).title}`);
    return 0;
  }
  if (args[0] === 'seed') {
    await seed();
    return 0;
  }
  const wanted = !args.length || args.includes('all') ? ids : args;
  for (const id of wanted) if (!ids.includes(id) || !CASES[id]) throw new Error(`unknown case ${id}`);
  for (const c of COMPONENTS) {
    if ((await tagDigest(REGISTRIES[0], `seed/${c.image}`, V3.tag)) !== V3[c.name]) throw new Error('the v3.1.1 seed is missing; run rehearse.sh seed first');
  }
  mkdirSync(OUT, { recursive: true });
  const results = [];
  for (const id of wanted) {
    const started = Date.now();
    const w = new World(id);
    let ok = true;
    let detail;
    try {
      detail = await CASES[id](w);
    } catch (err) {
      ok = false;
      detail = err instanceof Assert ? err.message : err.stack;
    }
    const seconds = Math.round((Date.now() - started) / 1000);
    const line = `${ok ? 'PASS' : 'FAIL'} ${id} ${caseFile(id).title} (${seconds}s)`;
    console.log(line);
    console.log(`  ${String(detail).split('\n').join('\n  ')}`);
    writeFileSync(join(w.out, 'result.txt'), `${line}\n${detail}\n`);
    results.push({ id, ok, seconds, detail: String(detail) });
  }
  const failed = results.filter((r) => !r.ok);
  writeFileSync(join(OUT, 'summary.json'), `${JSON.stringify(results, null, 2)}\n`);
  console.log(`\npassed ${results.length - failed.length} · failed ${failed.length}`);
  if (!process.env.REHEARSE_KEEP_WORK) rmSync(WORK, { recursive: true, force: true });
  return failed.length ? 1 : 0;
}

main().then((code) => process.exit(code), (err) => {
  console.error(`rehearse: ${err.message}`);
  process.exit(2);
});
