#!/usr/bin/env node
// Releases a merge of dev-dashboard into main by promoting the images that
// the dev build already built, scanned and pushed. Nothing is rebuilt.
//
// Run by .github/workflows/release.yml on every push to main, after the
// checks pass. In order, it:
//   1. stops unless the push is a plain push to main that the checkout holds
//      (a forced or deleted push fails; main moving on fails)
//   2. does nothing unless the push merges a dev-dashboard commit (two
//      parents, the previous main head first, a dev-dashboard commit second)
//   3. only checks a release that is already published for this merge
//   4. refuses a merge behind the latest release, then works out the version
//      with scripts/version.mjs and the major-release guard
//   5. refuses a version tag or release that belongs to another commit
//   6. finds the successful dev-dashboard push run of the merged commit,
//      downloads its digests, scan reports and CLI files, and checks the
//      built version, the merged files, the three platforms on both
//      registries, the six scan reports, the 11 CLI files and SHA256SUMS
//   7. writes release.json (checked against the T23.1 schema), the release
//      notes (CHANGELOG.md's section for the version and the commit list from
//      git-cliff) and checks the notes for attribution text
//   8. refuses a vX.Y.Z image tag that already points elsewhere, then
//      creates or resumes the draft (keyed by <!-- hhf-dev-merge <sha> -->)
//      and uploads the files
//   9. records every alias's current digest in release-journal.txt, uploads
//      it, and only then moves vX.Y.Z, stable and latest on Docker Hub and
//      GHCR with docker buildx imagetools create, checking each after
//  10. checks all 12 tags again and publishes the release, last.
// Each step that can fail stops before an unsafe write; running the job again
// resumes the draft (CONTRIBUTING.md, Releases, says how).
//
// RELEASE_DRY_RUN=true reads everything, writes the notes and files to the
// work folder and stops before the first write. A repository other than the
// production one must name a RELEASE_CONFIG file (rehearsals only).
//
// Node built-ins only. scripts/release.test.mjs covers it with a fake runner.
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { appendFileSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { assertMajorAllowed, computeVersion, latestStable, readRange } from './version.mjs';

export const PRODUCTION = Object.freeze({
  repository: 'hhftechnology/traefik-log-dashboard',
  devBranch: 'dev-dashboard',
  workflow: 'main.yml',
  namespace: 'hhftechnology',
  registries: ['docker.io', 'ghcr.io'],
  // Moved in this order: the agent first, so a dashboard is never ahead of
  // the agent it was tested with.
  components: [
    { name: 'agent', image: 'traefik-log-dashboard-agent' },
    { name: 'dashboard', image: 'traefik-log-dashboard' },
  ],
  platforms: ['linux/amd64', 'linux/arm64', 'linux/arm/v7'],
  cliFiles: 11,
});

const FILES = {
  changelog: 'CHANGELOG.md',
  openapi: 'api/openapi.yaml',
  schema: 'api/release/release-manifest.schema.json',
  minimumSafe: 'release/minimum-safe.json',
  compatibility: 'release/compatibility.txt',
  traefik: 'agent/pkg/logs/testdata/traefik/compose.fixtures.yml',
  cliff: 'cliff.toml',
  attribution: 'scripts/ci/attribution.sh',
};
const JOURNAL = 'release-journal.txt';
const SHA = /^[0-9a-f]{40}$/;
const DIGEST = /^sha256:[0-9a-f]{64}$/;
const VERSION = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;
const NOTES_LIMIT = 120000; // GitHub refuses a release body over 125,000 characters.

const marker = (merge) => `<!-- hhf-dev-merge ${merge} -->`;
const versionParts = (v) => VERSION.exec(v).slice(1).map(Number);
const compareVersions = (a, b) => {
  const [x, y] = [versionParts(a), versionParts(b)];
  return x[0] - y[0] || x[1] - y[1] || x[2] - y[2];
};
const archOf = (platform) => platform.split('/').slice(1).join('');

// The production settings, or a rehearsal's from RELEASE_CONFIG. A
// rehearsal may change the dev branch, the image namespace, the image names
// and the registries; nothing else.
export function settings(env, readText) {
  const repository = env.GITHUB_REPOSITORY ?? '';
  if (!/^[\w.-]+\/[\w.-]+$/.test(repository)) throw new Error('GITHUB_REPOSITORY is not set');
  if (repository === PRODUCTION.repository) {
    if (env.RELEASE_CONFIG) throw new Error('RELEASE_CONFIG is only for rehearsal repositories, not the production one');
    return structuredClone(PRODUCTION);
  }
  if (!env.RELEASE_CONFIG) {
    throw new Error(`${repository} is not the production repository; set RELEASE_CONFIG to a rehearsal config file`);
  }
  const config = JSON.parse(readText(env.RELEASE_CONFIG));
  const s = { ...structuredClone(PRODUCTION), repository };
  const known = ['devBranch', 'namespace', 'registries', 'images'];
  for (const key of Object.keys(config)) {
    if (!known.includes(key)) throw new Error(`RELEASE_CONFIG: unknown key ${key}`);
  }
  if (config.devBranch !== undefined) {
    if (!/^[\w./-]+$/.test(config.devBranch)) throw new Error('RELEASE_CONFIG: devBranch is not a branch name');
    s.devBranch = config.devBranch;
  }
  if (config.namespace !== undefined) {
    if (!/^[a-z0-9._-]+$/.test(config.namespace)) throw new Error('RELEASE_CONFIG: namespace is not valid');
    s.namespace = config.namespace;
  }
  if (config.registries !== undefined) {
    if (!Array.isArray(config.registries) || !config.registries.length ||
        !config.registries.every((r) => typeof r === 'string' && /^[a-z0-9.-]+(:\d+)?$/.test(r))) {
      throw new Error('RELEASE_CONFIG: registries must be a list of registry hosts');
    }
    s.registries = config.registries;
  }
  if (config.images !== undefined) {
    for (const c of s.components) {
      const image = config.images[c.name];
      if (image !== undefined) {
        if (!/^[a-z0-9._-]+$/.test(image)) throw new Error(`RELEASE_CONFIG: images.${c.name} is not valid`);
        c.image = image;
      }
    }
  }
  return s;
}

// A push merges dev-dashboard when it has two parents, the first is main's
// head before the push and the second is on dev-dashboard.
export function isDevMerge({ parents, before, onDev }) {
  return parents.length === 2 && parents[0] === before && onDev(parents[1]);
}

// Makes @name mentions inert: GitHub notifies nobody for "＠name". An @
// inside a word (an email address) or a code span is left alone.
export function inert(text) {
  return String(text)
    .split(/(`[^`\n]*`)/)
    .map((part, i) => (i % 2 ? part : part.replace(/(^|[^\w@＠])@(?=[A-Za-z0-9])/g, '$1＠')))
    .join('');
}

// A JSON Schema check for the keywords the release manifest schema uses.
// Returns a list of "path: problem" strings; empty when the value fits.
export function validateManifest(schema, value) {
  const errors = [];
  const resolve = (s) => {
    if (s && s.$ref) {
      const path = s.$ref.replace(/^#\//, '').split('/');
      return resolve(path.reduce((node, key) => node[key], schema));
    }
    return s;
  };
  const typeOf = (v) => (v === null ? 'null' : Array.isArray(v) ? 'array' : Number.isInteger(v) ? 'integer' : typeof v);
  const check = (raw, v, path) => {
    const s = resolve(raw);
    const fail = (message) => errors.push(`${path || '/'}: ${message}`);
    if (s.oneOf) {
      const fits = s.oneOf.filter((option) => {
        const saved = errors.length;
        check(option, v, path);
        const ok = errors.length === saved;
        errors.length = saved;
        return ok;
      }).length;
      if (fits !== 1) fail(`fits ${fits} of the allowed forms, not one`);
    }
    if ('const' in s && v !== s.const) fail(`must be ${JSON.stringify(s.const)}`);
    if (s.enum && !s.enum.includes(v)) fail(`must be one of ${s.enum.join(', ')}`);
    if (s.type) {
      const t = typeOf(v);
      if (!(s.type === t || (s.type === 'number' && t === 'integer'))) {
        fail(`must be ${s.type}`);
        return;
      }
    }
    if (typeof v === 'string') {
      const n = [...v].length;
      if (s.minLength !== undefined && n < s.minLength) fail(`is shorter than ${s.minLength}`);
      if (s.maxLength !== undefined && n > s.maxLength) fail(`is longer than ${s.maxLength}`);
      if (s.pattern && !new RegExp(s.pattern, 'u').test(v)) fail(`${JSON.stringify(v)} does not match ${s.pattern}`);
    }
    if (Array.isArray(v)) {
      if (s.minItems !== undefined && v.length < s.minItems) fail(`has fewer than ${s.minItems} items`);
      if (s.maxItems !== undefined && v.length > s.maxItems) fail(`has more than ${s.maxItems} items`);
      if (s.uniqueItems && new Set(v.map((x) => JSON.stringify(x))).size !== v.length) fail('has duplicate items');
      if (s.items) v.forEach((item, i) => check(s.items, item, `${path}/${i}`));
    }
    if (typeOf(v) === 'object') {
      const keys = Object.keys(v);
      for (const key of s.required ?? []) if (!(key in v)) fail(`${key} is missing`);
      if (s.minProperties !== undefined && keys.length < s.minProperties) fail(`has fewer than ${s.minProperties} entries`);
      if (s.maxProperties !== undefined && keys.length > s.maxProperties) fail(`has more than ${s.maxProperties} entries`);
      for (const key of keys) {
        if (s.propertyNames) check(s.propertyNames, key, `${path}/${key} (name)`);
        if (s.properties && key in s.properties) {
          check(s.properties[key], v[key], `${path}/${key}`);
        } else if (s.additionalProperties === false) {
          fail(`${key} is not allowed`);
        } else if (s.additionalProperties && typeof s.additionalProperties === 'object') {
          check(s.additionalProperties, v[key], `${path}/${key}`);
        }
      }
    }
  };
  check(schema, value, '');
  return errors;
}

// The release notes. Every text that comes from commits or the changelog is
// made inert; the notes hold no command a reader would run without seeing it.
export function renderNotes(o) {
  const url = `https://github.com/${o.repository}`;
  const lines = [marker(o.merge), ''];
  if (o.major) {
    const prevMajor = o.previous ? versionParts(o.previous.tag)[0] : versionParts(o.version)[0] - 1;
    lines.push('> [!IMPORTANT]');
    lines.push(`> **${o.version} is a new major release, and \`latest\` and \`stable\` now point to it.** ` +
      `Read [Upgrading from v${prevMajor}](${url}/blob/${o.merge}/README.md#upgrading-from-v${prevMajor}) before you move an existing install.`);
    if (o.previous) {
      lines.push('>');
      lines.push(`> To stay on ${o.previous.tag}, pin these images by digest before you pull again:`);
      for (const img of o.images) {
        lines.push(`> - \`${img.repositories[0]}@${o.previous.images[img.component]}\` (${img.component}, ${o.previous.tag})`);
      }
    }
    lines.push('');
  }
  const top = lines.join('\n');
  const rest = [];
  if (o.credits.length) {
    rest.push('## Credits', '');
    for (const c of o.credits) rest.push(`- ${inert(c)}`);
    rest.push('');
  }
  rest.push('## Images', '', 'Each tag below points to the same image index the dev build tested, on both registries.', '');
  rest.push('| Image | Tags | Index digest |', '|---|---|---|');
  for (const img of o.images) {
    for (const repo of img.repositories) {
      rest.push(`| \`${repo}\` | \`${o.version}\` \`stable\` \`latest\` | \`${img.digest}\` |`);
    }
  }
  rest.push('');
  rest.push('## CLI', '', 'The CLI files and `SHA256SUMS` are attached below. Check a download with `sha256sum --check --ignore-missing SHA256SUMS` ' +
    `and its build provenance with \`gh attestation verify <file> --repo ${o.repository}\`. \`release.json\` lists every digest and checksum.`, '');
  rest.push(`Tested with Traefik \`${o.traefik.tag}\` (\`${o.traefik.digest}\`). ` +
    `Built from [\`${o.source.slice(0, 12)}\`](${url}/commit/${o.source}) on ${o.devBranch ?? 'dev-dashboard'}, ` +
    `merged as [\`${o.merge.slice(0, 12)}\`](${url}/commit/${o.merge}).`, '');
  const middle = rest.join('\n');
  const compare = o.last ? `\n[All changes since ${o.last}](${url}/compare/${o.last}...${o.version})\n` : '\n';
  // GitHub refuses a body over 125,000 characters: the changelog section
  // gets the room first, then the commit list; each is cut at a line with a
  // pointer to where the rest is.
  let room = NOTES_LIMIT - top.length - middle.length - compare.length - 600;
  const cut = (text, note) => {
    if (text.length <= room) {
      room -= text.length;
      return text;
    }
    const kept = text.slice(0, Math.max(0, room)).replace(/\n[^\n]*$/, '');
    room = 0;
    return `${kept}\n\n_${note}_`;
  };
  const section = cut(inert(o.section.replace(/^### /gm, '#### ').replace(/^## /gm, '### ')).trim(),
    'The list is cut here to fit the release page; CHANGELOG.md, attached below, has all of it.');
  const commits = cut(inert(o.commits.replace(/^## /gm, '### ')).trim(),
    'The list is cut here to fit the release page; the comparison link below has every commit.');
  return `${top}\n## What changed\n\n${section}\n\n${middle}\n## Commits\n\n${commits}\n${compare}`;
}

// The section of CHANGELOG.md for a version (without the v), or null.
export function changelogSection(text, version) {
  const lines = text.split('\n');
  const start = lines.findIndex((l) => l.startsWith(`## [${version}]`));
  if (start === -1) return null;
  const out = [];
  for (const line of lines.slice(start + 1)) {
    if (/^## \[/.test(line) || /^\[[^\]]+\]: /.test(line) || /^<!-- carried-over-history/.test(line)) break;
    out.push(line);
  }
  return out.join('\n').trim() || null;
}

function command(file, args, { input, cwd } = {}) {
  try {
    return execFileSync(file, args, {
      encoding: 'utf8', input, cwd, maxBuffer: 64 * 1024 * 1024, stdio: ['pipe', 'pipe', 'pipe'],
    });
  } catch (err) {
    const detail = String(err.stderr ?? '').trim().split('\n').slice(-3).join(' | ');
    const e = new Error(`${file} ${args[0] ?? ''} ${args[1] ?? ''} failed${detail ? `: ${detail}` : ''}`);
    e.status = err.status;
    throw e;
  }
}

export function release(env = process.env, io = {}) {
  const run = io.run ?? command;
  const root = io.root ?? process.cwd();
  const work = io.work ?? mkdtempSync(join(tmpdir(), 'tld-release-'));
  const log = io.log ?? ((m) => console.log(m));
  const dry = env.RELEASE_DRY_RUN === 'true';
  const read = (f) => readFileSync(join(root, f), 'utf8');
  const out = (s) => String(s ?? '').replace(/\s+$/, '');
  const git = (args) => out(run('git', args, { cwd: root }));
  const gh = (args) => out(run('gh', args, { cwd: root }));
  const docker = (args) => out(run('docker', args, { cwd: root }));
  // Runs fn; a command that exits 1 gives false (or null), anything else throws.
  const yes = (fn) => {
    try {
      fn();
      return true;
    } catch (err) {
      if (err.status === 1) return false;
      throw err;
    }
  };
  const quiet = (fn) => {
    try {
      return fn();
    } catch (err) {
      if (err.status === 1) return null;
      throw err;
    }
  };
  const summary = (text) => {
    if (env.GITHUB_STEP_SUMMARY) appendFileSync(env.GITHUB_STEP_SUMMARY, `${text}\n`);
  };
  const warn = (text) => {
    log(env.GITHUB_ACTIONS === 'true' ? `::warning::${text}` : `warning: ${text}`);
    summary(`> [!WARNING]\n> ${text}\n`);
  };

  // 1. The push itself.
  if (env.GITHUB_EVENT_NAME !== 'push' || env.GITHUB_REF !== 'refs/heads/main') return 'Not a push to main; nothing to release';
  const s = settings(env, (p) => readFileSync(p, 'utf8'));
  if (!dry && env.PROMOTE_IMAGES !== 'true') {
    throw new Error('PROMOTE_IMAGES is not true: a release always promotes its images (RELEASE_DRY_RUN=true tries it without writing)');
  }
  if (!env.GITHUB_EVENT_PATH) throw new Error('GITHUB_EVENT_PATH is not set');
  const event = JSON.parse(readFileSync(env.GITHUB_EVENT_PATH, 'utf8'));
  if (event.forced) throw new Error('This push to main was forced; a forced push is never released. Restore main and merge again');
  if (event.deleted) throw new Error('This push deleted main; nothing to release');
  const merge = env.GITHUB_SHA;
  const before = env.BEFORE_SHA;
  if (!SHA.test(merge ?? '') || !SHA.test(before ?? '') || /^0+$/.test(before)) {
    throw new Error('GITHUB_SHA and BEFORE_SHA must name the pushed commit and main before it');
  }
  if (git(['rev-parse', 'HEAD']) !== merge) throw new Error(`The checkout is not ${merge}`);
  const originMain = git(['rev-parse', '--verify', '-q', 'refs/remotes/origin/main']);
  if (originMain !== merge) {
    throw new Error(`main has moved on to ${originMain} since ${merge} was pushed. Check main by hand; this run releases nothing`);
  }

  // 2. Is it a dev-dashboard merge?
  const originDev = git(['rev-parse', '--verify', '-q', `refs/remotes/origin/${s.devBranch}`]);
  const isAncestor = (a, b) => yes(() => git(['merge-base', '--is-ancestor', a, b]));
  const parentsOf = (c) => git(['show', '-s', '--format=%P', c]).split(/\s+/).filter(Boolean);
  const parents = parentsOf(merge);
  if (!isDevMerge({ parents, before, onDev: (c) => isAncestor(c, originDev) })) {
    const message = `Not a dev merge: ${merge} does not merge ${s.devBranch} into main; nothing to release`;
    summary(message);
    return message;
  }
  const source = parents[1];

  // 3. Already released? Then only check it.
  const releases = JSON.parse(gh(['api', '--paginate', '--slurp', `repos/${s.repository}/releases?per_page=100`])).flat();
  const own = releases.find((r) => (r.body ?? '').includes(marker(merge)));
  const inspect = (ref) => JSON.parse(docker(['buildx', 'imagetools', 'inspect', ref, '--format', '{{json .Manifest}}']));
  const platformsOf = (index) => Object.fromEntries((index.manifests ?? [])
    .filter((m) => m.annotations?.['vnd.docker.reference.type'] !== 'attestation-manifest')
    .map((m) => [[m.platform.os, m.platform.architecture, m.platform.variant].filter(Boolean).join('/'), m.digest]));
  const holds = (ref, img) => {
    const index = quiet(() => inspect(ref));
    if (!index || index.digest !== img.digest) return false;
    const got = platformsOf(index);
    return Object.keys(got).length === img.platforms.length && img.platforms.every((p) => got[p.platform] === p.digest);
  };
  if (own && !own.draft) return verifyPublished(own);
  if (own && own.target_commitish !== merge) {
    throw new Error(`The draft ${own.tag_name} for this merge targets ${own.target_commitish}, not this merge. Delete or fix that draft by hand`);
  }

  // 4. Behind the latest release? Then the version.
  const allTags = git(['tag', '--list']).split('\n').map((t) => t.trim()).filter(Boolean);
  const last = latestStable(allTags);
  if (last) {
    const lastCommit = git(['rev-parse', '-q', '--verify', `refs/tags/${last}^{commit}`]);
    const lastParents = parentsOf(lastCommit);
    const lastSource = lastParents.length === 2 ? lastParents[1] : lastCommit;
    if (!isAncestor(lastCommit, merge) || (source !== lastSource && isAncestor(source, lastSource))) {
      throw new Error(`Behind the latest release: ${source} is older than ${last}. Never release an older merge; stop here`);
    }
  }
  const range = readRange(git, source);
  const unconventional = [];
  const version = computeVersion(range.tags, range.messages, { onUnconventional: (x) => unconventional.push(x) });
  assertMajorAllowed({ version, last: range.last, allowMajor: env.RELEASE_ALLOW_MAJOR });
  if (unconventional.length) log(`${unconventional.length} commit(s) since ${range.last} are not Conventional Commits; counted as patches`);
  if (own && own.tag_name !== version) {
    throw new Error(`The draft for this merge is ${own.tag_name}, but its commits give ${version}. Check the draft by hand`);
  }

  // 5. Tags and releases that belong to another commit.
  const tagCommit = quiet(() => git(['rev-parse', '-q', '--verify', `refs/tags/${version}^{commit}`]));
  if (tagCommit && tagCommit !== merge) throw new Error(`${version} already exists on ${tagCommit}, not on this merge`);
  const clash = releases.find((r) => r.tag_name === version && r !== own);
  if (clash) throw new Error(`A ${clash.draft ? 'draft' : 'release'} named ${version} already exists for another merge`);

  // 6. The dev build of the merged commit.
  const tree = (c) => git(['rev-parse', `${c}^{tree}`]);
  if (tree(source) !== tree(merge)) {
    throw new Error(`The merged files differ from the dev build: ${merge} and ${source} hold different trees. Merge ${s.devBranch} without changes`);
  }
  const runs = JSON.parse(gh(['run', 'list', '--workflow', s.workflow, '--branch', s.devBranch, '--commit', source,
    '--event', 'push', '--status', 'success', '--json', 'databaseId,event,headSha,conclusion', '--limit', '20']));
  const devRun = runs.find((r) => r.event === 'push' && r.headSha === source && r.conclusion === 'success');
  if (!devRun) {
    throw new Error(`No successful ${s.devBranch} build of ${source}. Wait for it to pass, or run it again if its artifacts expired, then re-run this job`);
  }
  const dl = join(work, 'dev-run');
  gh(['run', 'download', String(devRun.databaseId), '--dir', dl, '--pattern', 'digest-*', '--pattern', 'scan-*', '--pattern', 'cli-dist']);
  const images = [];
  for (const c of s.components) {
    const file = join(dl, `digest-${c.name}`, `${c.name}.digest`);
    if (!existsSync(file)) throw new Error(`The dev run has no digest-${c.name} artifact`);
    const [name, digest, built, ...rest] = readFileSync(file, 'utf8').trim().split(/\s+/);
    if (name !== c.name || !DIGEST.test(digest ?? '') || rest.length) throw new Error(`digest-${c.name} is not "<component> <digest> <version>"`);
    if (built !== version) {
      throw new Error(`The ${c.name} candidate was built as ${built}, but this release is ${version}. Rebuild dev-dashboard with the current release tags`);
    }
    const repositories = s.registries.map((r) => `${r}/${s.namespace}/${c.image}`);
    let platforms = null;
    for (const repo of repositories) {
      const index = inspect(`${repo}@${digest}`);
      if (index.digest !== digest) throw new Error(`${repo} holds ${index.digest} for ${digest}`);
      const got = platformsOf(index);
      const listed = Object.keys(got).sort().join(', ');
      if (listed !== [...s.platforms].sort().join(', ')) {
        throw new Error(`${repo}@${digest} lists the platforms ${listed}, not ${s.platforms.join(', ')}`);
      }
      if (platforms && JSON.stringify(platforms) !== JSON.stringify(got)) throw new Error(`${c.image} differs between registries`);
      platforms = got;
    }
    for (const p of s.platforms) {
      const report = join(dl, `scan-${c.name}`, `${c.name}-${archOf(p)}.json`);
      let ok = false;
      try {
        ok = JSON.parse(readFileSync(report, 'utf8')).SchemaVersion === 2;
      } catch {
        ok = false;
      }
      if (!ok) throw new Error(`The ${c.name} ${p} scan report is missing or unreadable`);
    }
    images.push({
      component: c.name, image: c.image, digest, repositories,
      platforms: s.platforms.map((p) => ({ platform: p, digest: platforms[p] })),
    });
  }
  const cliDir = join(dl, 'cli-dist');
  const cliNames = existsSync(cliDir) ? readdirSync(cliDir).sort() : [];
  const prefix = `traefik-log-dashboard-cli-${version}-`;
  const binaries = cliNames.filter((n) => n.startsWith(prefix));
  if (binaries.length !== s.cliFiles || cliNames.length !== s.cliFiles + 1 || !cliNames.includes('SHA256SUMS')) {
    throw new Error(`The dev run's cli-dist holds ${cliNames.length} files, not ${s.cliFiles} CLI files named ${prefix}* and SHA256SUMS`);
  }
  const sums = {};
  for (const line of readFileSync(join(cliDir, 'SHA256SUMS'), 'utf8').split('\n').filter(Boolean)) {
    const m = /^([0-9a-f]{64}) [ *](\S+)$/.exec(line);
    if (!m) throw new Error('SHA256SUMS has a line that is not "<sha256>  <file>"');
    sums[m[2]] = m[1];
  }
  if (Object.keys(sums).sort().join(' ') !== binaries.join(' ')) throw new Error('SHA256SUMS does not list exactly the CLI files');
  for (const name of binaries) {
    const actual = createHash('sha256').update(readFileSync(join(cliDir, name))).digest('hex');
    if (actual !== sums[name]) throw new Error(`${name} does not match SHA256SUMS`);
  }
  for (const name of [...binaries, 'SHA256SUMS']) {
    gh(['attestation', 'verify', join(cliDir, name), '--repo', s.repository]);
  }

  // 7. release.json and the notes.
  const traefikPin = /image:\s*traefik:(v[0-9][^@\s]*)@(sha256:[0-9a-f]{64})/.exec(read(FILES.traefik));
  if (!traefikPin) throw new Error(`${FILES.traefik} does not pin traefik:<tag>@<digest>`);
  const traefik = { tag: traefikPin[1], digest: traefikPin[2] };
  const newest = quiet(() => gh(['api', 'repos/traefik/traefik/releases/latest', '--jq', '.tag_name']));
  if (newest && VERSION.test(newest) && VERSION.test(traefik.tag) && compareVersions(newest, traefik.tag) > 0) {
    warn(`Traefik ${newest} is newer than ${traefik.tag}, which this release was tested with. Plan a test of ${newest}.`);
  } else if (!newest) {
    warn('Could not read the latest Traefik release; the tested one is recorded.');
  }
  const api = /^info:[ \t]*\n(?:[ \t]+.*\n)*?[ \t]+version:[ \t]*['"]?([^'"\s]+)/m.exec(read(FILES.openapi));
  if (!api) throw new Error(`${FILES.openapi} has no info.version`);
  const minimumSafe = JSON.parse(read(FILES.minimumSafe));
  for (const [part, v] of Object.entries(minimumSafe)) {
    if (typeof v !== 'string' || !VERSION.test(v) || compareVersions(v, version) > 0) {
      throw new Error(`The minimum safe ${part} version ${v} in ${FILES.minimumSafe} is not a release at or below ${version}`);
    }
  }
  let previous = null;
  if (range.last) {
    const found = {};
    for (const img of images) {
      for (const tag of [range.last, range.last.slice(1)]) {
        const index = quiet(() => inspect(`${img.repositories[0]}:${tag}`));
        if (index && DIGEST.test(index.digest ?? '')) {
          found[img.component] = index.digest;
          break;
        }
      }
    }
    if (found.agent && found.dashboard) {
      previous = { tag: range.last, images: { dashboard: found.dashboard, agent: found.agent } };
    } else {
      warn(`No ${range.last} images found on ${s.registries[0]}; release.json records no previous release.`);
    }
  }
  const major = Boolean(range.last) && versionParts(version)[0] > versionParts(range.last)[0];
  if (major && !previous) throw new Error(`Cannot write the ${range.last} pin-by-digest notes for this new major release: its images were not found`);
  const manifest = {
    schemaVersion: 1,
    version,
    revision: source,
    merge,
    apiVersion: api[1],
    images: Object.fromEntries(images.map((img) => [img.component, {
      digest: img.digest, platforms: img.platforms, repositories: img.repositories,
    }])),
    cli: { files: Object.fromEntries(binaries.map((n) => [n, sums[n]])) },
    traefik,
    minimumSafe,
    compatibility: read(FILES.compatibility).trim(),
    previous,
  };
  const problems = validateManifest(JSON.parse(read(FILES.schema)), manifest);
  if (problems.length) throw new Error(`release.json does not fit ${FILES.schema}: ${problems.join('; ')}`);

  const section = changelogSection(read(FILES.changelog), version.slice(1));
  if (!section) {
    throw new Error(`CHANGELOG.md has no section for ${version.slice(1)}. Rename [Unreleased] to [${version.slice(1)}] on ${s.devBranch} before the merge`);
  }
  const commits = out(run(env.GIT_CLIFF || 'git-cliff', ['--config', join(root, FILES.cliff), '--strip', 'all', '--tag', version,
    range.last ? `${range.last}..${source}` : source], { cwd: root }));
  const credits = [...new Set(range.messages.flatMap((m) => [...m.matchAll(/^Adapted from #(\d+) by (.+)$/gm)]
    .map((x) => `Adapted from #${x[1]} by ${x[2].trim()}`)))];
  const notes = renderNotes({
    repository: s.repository, devBranch: s.devBranch, version, last: range.last, merge, source, section, commits, credits,
    previous, major, images, traefik,
  });
  try {
    run('bash', [join(root, FILES.attribution), '--text', 'The release notes'], { input: notes, cwd: root });
  } catch (err) {
    throw new Error(`The release notes failed the attribution check; nothing was written (${err.message.trim()})`);
  }
  const notesFile = join(work, 'notes.md');
  writeFileSync(notesFile, `${notes}\n`);
  const assets = join(work, 'assets');
  mkdirSync(assets, { recursive: true });
  writeFileSync(join(assets, 'release.json'), `${JSON.stringify(manifest, null, 2)}\n`);
  copyFileSync(join(root, FILES.changelog), join(assets, 'CHANGELOG.md'));
  for (const name of [...binaries, 'SHA256SUMS']) copyFileSync(join(cliDir, name), join(assets, name));

  // 8. Image tags as they stand, and the vX.Y.Z guard.
  const targets = [];
  for (const alias of [version, 'stable', 'latest']) {
    for (const img of images) {
      for (const repo of img.repositories) {
        const ref = `${repo}:${alias}`;
        const index = quiet(() => inspect(ref));
        targets.push({ alias, img, repo, ref, current: index ? index.digest : null });
      }
    }
  }
  for (const t of targets) {
    if (t.alias === version && t.current && t.current !== t.img.digest) {
      throw new Error(`${t.ref} already points to ${t.current}, not ${t.img.digest}. A version tag is never moved; stop and check by hand`);
    }
  }
  summary(`## Release ${version}\n\nMerge \`${merge}\` of \`${source}\` (dev run ${devRun.databaseId}).\n`);

  if (dry) {
    const plan = targets.map((t) => `- ${t.ref}: ${t.current ?? 'none'} -> ${t.img.digest}`).join('\n');
    summary(`### Dry run: nothing written\n\n${plan}\n`);
    log(plan);
    return `Dry run: ${version} from ${source}; notes and files in ${work}`;
  }

  // 9. The draft, the files and the journal, then the tags.
  if (!own) {
    gh(['release', 'create', version, '--draft', '--target', merge, '--title', `Traefik Log Dashboard ${version}`, '--notes-file', notesFile]);
  }
  gh(['release', 'upload', version, ...readdirSync(assets).sort().map((n) => join(assets, n)), '--clobber']);
  const journalDir = join(work, 'journal');
  let journalText;
  if (own && (own.assets ?? []).some((a) => a.name === JOURNAL)) {
    // A resume keeps the first run's journal: it holds the digests from
    // before any tag moved.
    gh(['release', 'download', version, '--pattern', JOURNAL, '--dir', journalDir]);
    journalText = readFileSync(join(journalDir, JOURNAL), 'utf8');
    const journal = Object.fromEntries(journalText.split('\n').filter((l) => l && !l.startsWith('#')).map((l) => l.split(' ')));
    for (const t of targets) {
      const was = journal[t.ref];
      if (was === undefined) throw new Error(`The journal of this draft has no line for ${t.ref}; stop and check by hand`);
      const known = was === 'none' ? t.current === null : t.current === was;
      if (t.current !== t.img.digest && !known) {
        throw new Error(`${t.ref} points to ${t.current ?? 'nothing'}, which is neither its journaled previous ${was} nor this release's ${t.img.digest}. Stop and check by hand`);
      }
    }
  } else {
    journalText = [`# ${version} release journal: each tag and the digest it held before this release (none: no tag).`,
      `# merge ${merge} source ${source}`,
      ...targets.map((t) => `${t.ref} ${t.current ?? 'none'}`), ''].join('\n');
    mkdirSync(journalDir, { recursive: true });
    writeFileSync(join(journalDir, JOURNAL), journalText);
    gh(['release', 'upload', version, join(journalDir, JOURNAL), '--clobber']);
  }
  if (env.RELEASE_JOURNAL) writeFileSync(env.RELEASE_JOURNAL, journalText);
  summary(`### Journal (tag: digest before this release)\n\n\`\`\`\n${journalText.trim()}\n\`\`\`\n`);

  for (const t of targets) {
    if (t.current !== t.img.digest) docker(['buildx', 'imagetools', 'create', '-t', t.ref, `${t.repo}@${t.img.digest}`]);
    if (!holds(t.ref, t.img)) throw new Error(`${t.ref} does not hold ${t.img.digest} after the write`);
    log(`${t.ref} -> ${t.img.digest}`);
  }

  // 10. Every tag once more, then publish.
  const wrong = targets.filter((t) => !holds(t.ref, t.img)).map((t) => t.ref);
  if (wrong.length) throw new Error(`These tags do not hold the expected index: ${wrong.join(', ')}`);
  gh(['release', 'edit', version, '--draft=false', '--latest']);
  const message = `Published ${version}: https://github.com/${s.repository}/releases/tag/${version}`;
  summary(message);
  return message;

  // A rerun after the release was published: check it and write nothing.
  function verifyPublished(published) {
    const tag = published.tag_name;
    const dir = join(work, 'published');
    gh(['release', 'download', tag, '--pattern', 'release.json', '--dir', dir]);
    const m = JSON.parse(readFileSync(join(dir, 'release.json'), 'utf8'));
    const problems = validateManifest(JSON.parse(read(FILES.schema)), m);
    if (problems.length || m.version !== tag || m.merge !== merge) throw new Error(`The published release.json of ${tag} is not this merge's`);
    const names = new Set((published.assets ?? []).map((a) => a.name));
    const missing = ['release.json', 'CHANGELOG.md', 'SHA256SUMS', JOURNAL, ...Object.keys(m.cli.files)].filter((n) => !names.has(n));
    if (missing.length) throw new Error(`${tag} is published without ${missing.join(', ')}`);
    const tags = git(['tag', '--list']).split('\n').map((t) => t.trim()).filter(Boolean);
    const aliases = latestStable([...tags, tag]) === tag ? [tag, 'stable', 'latest'] : [tag];
    const bad = [];
    for (const alias of aliases) {
      for (const c of s.components) {
        const img = m.images[c.name];
        for (const repo of img.repositories) {
          if (!holds(`${repo}:${alias}`, img)) bad.push(`${repo}:${alias}`);
        }
      }
    }
    if (bad.length) throw new Error(`${tag} is published, but these tags do not hold its images: ${bad.join(', ')}`);
    const message = `Already published ${tag}; every tag and file checked, nothing written`;
    summary(message);
    return message;
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    console.log(release());
  } catch (err) {
    console.error(process.env.GITHUB_ACTIONS === 'true' ? `::error::${err.message}` : `release: ${err.message}`);
    process.exit(1);
  }
}
