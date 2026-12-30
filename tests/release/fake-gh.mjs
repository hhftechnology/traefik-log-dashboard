#!/usr/bin/env node
// A stand-in for the gh CLI in the release rehearsal (tests/release/rehearse.sh).
// It serves only the calls scripts/release.mjs makes, from a JSON state file,
// and never opens a network connection:
//
//   api --paginate --slurp repos/<repo>/releases?per_page=100
//   api repos/traefik/traefik/releases/latest --jq .tag_name
//   run list --workflow W --branch B --commit C --event push --status success --json ... --limit N
//   run download <id> --dir D --pattern P...
//   attestation verify <file> --repo <repo>
//   release create <tag> --draft --target <sha> --title T --notes-file F
//   release upload <tag> <file>... --clobber
//   release download <tag> --pattern P --dir D
//   release edit <tag> --draft=false --latest
//
// FAKE_GH_STATE names the state file and FAKE_GH_LOG the call log (one JSON
// line per call: the arguments, whether it wrote, and how it ended). A call
// for any repository other than the state's, or for the production
// repository, is refused and logged as "blocked". Publishing a release
// creates its tag in the state's bare origin repository, as GitHub does.
//
// Faults, read from state.faults and used once each:
//   uploadFailAfter: n   the next upload copies n files, then fails
//   dropJournal: true    uploads of release-journal.txt are accepted but not
//                        kept (the reproduce-first check of R13)
//   publishFail: true    the next release edit fails
import { execFileSync } from 'node:child_process';
import { appendFileSync, copyFileSync, cpSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { basename, join } from 'node:path';

const PRODUCTION = 'hhftechnology/traefik-log-dashboard';
const JOURNAL = 'release-journal.txt';
const args = process.argv.slice(2);
const stateFile = process.env.FAKE_GH_STATE;
const logFile = process.env.FAKE_GH_LOG;

function record(entry) {
  if (logFile) appendFileSync(logFile, `${JSON.stringify({ args, ...entry })}\n`);
}
function fail(message, code = 1, extra = {}) {
  record({ result: 'error', message, ...extra });
  process.stderr.write(`${message}\n`);
  process.exit(code);
}
if (!stateFile || !existsSync(stateFile)) fail('fake gh: FAKE_GH_STATE is not set', 2);
const state = JSON.parse(readFileSync(stateFile, 'utf8'));
const save = () => writeFileSync(stateFile, `${JSON.stringify(state, null, 2)}\n`);
const opt = (name) => {
  const i = args.indexOf(name);
  return i === -1 ? undefined : args[i + 1];
};
const opts = (name) => args.flatMap((a, i) => (a === name ? [args[i + 1]] : []));
const done = (out, wrote = false) => {
  record({ result: 'ok', wrote });
  if (out !== undefined) process.stdout.write(typeof out === 'string' ? out : `${JSON.stringify(out)}\n`);
  process.exit(0);
};
const guard = (repo) => {
  if (repo === PRODUCTION || repo !== state.repository) {
    fail(`fake gh: refused a call for ${repo}; only ${state.repository} is served`, 3, { blocked: true });
  }
};
const assetDir = (rel) => join(state.assetsRoot, String(rel.id));
const releaseByTag = (tag) => state.releases.find((r) => r.tag_name === tag);
const glob = (pattern) => new RegExp(`^${pattern.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.')}$`);
const view = (r) => ({
  id: r.id, tag_name: r.tag_name, draft: r.draft, prerelease: false, target_commitish: r.target_commitish, name: r.name,
  body: r.body, published_at: r.published_at ?? null, assets: (existsSync(assetDir(r)) ? readdirSync(assetDir(r)).sort() : []).map((name) => ({ name })),
});
const takeFault = (name) => {
  const v = state.faults?.[name];
  if (v === undefined) return undefined;
  delete state.faults[name];
  save();
  return v;
};

const [group, verb] = args;

if (group === 'api') {
  const path = args.find((a, i) => i > 0 && !a.startsWith('-') && args[i - 1] !== '--jq');
  if (path === 'repos/traefik/traefik/releases/latest') {
    if (!state.traefikLatest) fail('fake gh: HTTP 404 (no latest Traefik release served)', 1);
    done(`${state.traefikLatest}\n`);
  }
  const m = /^repos\/([^/]+\/[^/]+)\/releases\?per_page=100$/.exec(path ?? '');
  if (!m) fail(`fake gh: unsupported api call ${path}`, 2);
  guard(m[1]);
  const list = state.releases.map(view);
  done(args.includes('--slurp') ? [list] : list);
}

if (group === 'run' && verb === 'list') {
  const runs = state.runs.filter((r) => r.workflow === opt('--workflow') && r.branch === opt('--branch') &&
    r.headSha === opt('--commit') && r.event === opt('--event') && r.conclusion === opt('--status'));
  done(runs.slice(0, Number(opt('--limit') ?? 20)).map((r) => ({ databaseId: r.databaseId, event: r.event, headSha: r.headSha, conclusion: r.conclusion })));
}

if (group === 'run' && verb === 'download') {
  const run = state.runs.find((r) => String(r.databaseId) === args[2]);
  if (!run) fail(`fake gh: no run ${args[2]}`, 1);
  const dir = opt('--dir');
  const patterns = opts('--pattern').map(glob);
  let n = 0;
  for (const name of readdirSync(run.artifactsDir)) {
    if (patterns.length && !patterns.some((p) => p.test(name))) continue;
    cpSync(join(run.artifactsDir, name), join(dir, name), { recursive: true });
    n += 1;
  }
  if (!n) fail('fake gh: no artifact matches', 1);
  done();
}

if (group === 'attestation' && verb === 'verify') {
  guard(opt('--repo'));
  if ((state.attestationFail ?? []).includes(basename(args[2]))) fail(`fake gh: no attestation for ${basename(args[2])}`, 1);
  done('Verification succeeded!\n');
}

if (group === 'release') {
  if (process.env.GH_REPO) guard(process.env.GH_REPO);
  guard(state.repository);
  const tag = args[2];
  if (verb === 'create') {
    if (releaseByTag(tag)) fail(`fake gh: a release with tag ${tag} already exists`, 1);
    const id = state.nextId++;
    const rel = {
      id, tag_name: tag, draft: args.includes('--draft'), target_commitish: opt('--target'), name: opt('--title'),
      body: readFileSync(opt('--notes-file'), 'utf8'),
    };
    state.releases.push(rel);
    mkdirSync(assetDir(rel), { recursive: true });
    save();
    done(`https://github.invalid/${state.repository}/releases/tag/untagged-${id}\n`, true);
  }
  const rel = releaseByTag(tag);
  if (!rel) fail(`fake gh: release not found: ${tag}`, 1);
  if (verb === 'upload') {
    const files = args.slice(3).filter((a) => !a.startsWith('--'));
    const clobber = args.includes('--clobber');
    const failAfter = takeFault('uploadFailAfter');
    const dropJournal = Boolean(state.faults?.dropJournal);
    let copied = 0;
    for (const f of files) {
      if (failAfter !== undefined && copied === failAfter) {
        fail(`fake gh: upload of ${basename(f)} failed: connection reset by peer`, 1, { wrote: copied > 0, copied });
      }
      const dest = join(assetDir(rel), basename(f));
      if (existsSync(dest) && !clobber) fail(`fake gh: asset ${basename(f)} already exists`, 1);
      if (dropJournal && basename(f) === JOURNAL) {
        copied += 1;
        continue;
      }
      copyFileSync(f, dest);
      copied += 1;
    }
    done(undefined, true);
  }
  if (verb === 'download') {
    const dir = opt('--dir');
    const pattern = glob(opt('--pattern') ?? '*');
    const names = readdirSync(assetDir(rel)).filter((n) => pattern.test(n));
    if (!names.length) fail(`fake gh: no assets match the pattern for ${tag}`, 1);
    mkdirSync(dir, { recursive: true });
    for (const n of names) copyFileSync(join(assetDir(rel), n), join(dir, n));
    done();
  }
  if (verb === 'edit') {
    if (takeFault('publishFail')) fail('fake gh: HTTP 502 while publishing', 1);
    if (args.includes('--draft=false')) {
      // GitHub creates the tag at the target when a draft is published.
      const existing = (() => {
        try {
          return execFileSync('git', ['--git-dir', state.originGit, 'rev-parse', '-q', '--verify', `refs/tags/${tag}^{commit}`], { encoding: 'utf8' }).trim();
        } catch {
          return '';
        }
      })();
      if (existing && existing !== rel.target_commitish) fail(`fake gh: tag ${tag} already exists on ${existing}`, 1);
      if (!existing) execFileSync('git', ['--git-dir', state.originGit, 'tag', tag, rel.target_commitish]);
      rel.draft = false;
      rel.published_at = new Date().toISOString().replace(/\.\d+Z$/, 'Z');
      rel.published_order = (state.publishCount = (state.publishCount ?? 0) + 1);
    }
    if (args.includes('--latest')) state.latest = tag;
    save();
    done(`https://github.invalid/${state.repository}/releases/tag/${tag}\n`, true);
  }
}

fail(`fake gh: unsupported call: ${args.join(' ')}`, 2);
