#!/usr/bin/env node
// The version a dev candidate is built as, and that a release is later tagged
// with: the latest stable vX.Y.Z tag, raised by the Conventional Commits
// since it. A ! after the type or a BREAKING CHANGE: (or BREAKING-CHANGE:)
// footer raises the major, any feat the minor, anything else the patch. A
// subject that is not a Conventional Commit counts as a patch. Merge commits
// are not counted. Node built-ins only; scripts/version.test.mjs covers it.
//
// The dev build refuses a new major unless the repository variable
// RELEASE_ALLOW_MAJOR names it, so a stray ! cannot ship a new major.
//
// Usage: node scripts/version.mjs --source <revision>
//        prints tag=vX.Y.Z (for $GITHUB_OUTPUT); reads RELEASE_ALLOW_MAJOR.
//        Exit 0 done, 1 refused or failed, 2 usage error.
import { execFileSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';
import { HEADER } from './commit-format.mjs';

export const INITIAL = 'v0.1.0';
const STABLE = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;
const FOOTER = /^BREAKING[ -]CHANGE: \S/;
const LEVELS = ['patch', 'minor', 'major'];

function parts(tag) {
  const m = STABLE.exec(tag);
  return m ? m.slice(1).map(Number) : null;
}

function compare(a, b) {
  return a[0] - b[0] || a[1] - b[1] || a[2] - b[2];
}

// The highest vX.Y.Z tag, compared by number; prerelease and other tags are
// ignored. null when there is none.
export function latestStable(tags) {
  let best = null;
  for (const tag of tags) {
    const p = parts(String(tag).trim());
    if (p && (!best || compare(p, best) > 0)) best = p;
  }
  return best ? `v${best.join('.')}` : null;
}

// The bump the commit messages call for: 'major', 'minor' or 'patch'.
// onUnconventional is called with each subject that is not a Conventional
// Commit; it still counts as a patch.
export function bumpLevel(messages, { onUnconventional = () => {} } = {}) {
  if (!messages.length) throw new Error('no commits to version');
  let level = 0;
  for (const message of messages) {
    const [subject, ...body] = String(message).split('\n');
    const m = HEADER.exec(subject);
    if (!m) onUnconventional(subject);
    if ((m && m[4] === '!') || body.some((line) => FOOTER.test(line))) {
      level = 2;
    } else if (m && m[1] === 'feat') {
      level = Math.max(level, 1);
    }
  }
  return LEVELS[level];
}

// The next version for these tags and the commit messages since the latest
// stable one.
export function computeVersion(tags, messages, { initial = INITIAL, onUnconventional } = {}) {
  const last = latestStable(tags);
  if (!messages.length) {
    throw new Error(`no commits since ${last ?? 'the start'}; there is nothing to version`);
  }
  const level = bumpLevel(messages, { onUnconventional });
  if (!last) return initial;
  const [major, minor, patch] = parts(last);
  if (level === 'major') return `v${major + 1}.0.0`;
  if (level === 'minor') return `v${major}.${minor + 1}.0`;
  return `v${major}.${minor}.${patch + 1}`;
}

// Reads the tags and the non-merge commit messages from the latest stable
// tag to source. git is called with an argument list and returns stdout.
// The range needs no ancestry: <last>..<source> is every commit source
// reaches that the tag does not.
export function readRange(git, source) {
  const tags = git(['tag', '--list']).split('\n').map((t) => t.trim()).filter(Boolean);
  const last = latestStable(tags);
  const range = last ? `${last}..${source}` : source;
  const messages = git(['log', '--no-merges', '--format=%B%x00', range])
    .split('\0').map((m) => m.trim()).filter(Boolean);
  return { tags, last, messages };
}

// Refuses a version whose major is above the latest stable one unless
// allowMajor (RELEASE_ALLOW_MAJOR) names that major.
export function assertMajorAllowed({ version, last, allowMajor }) {
  if (!last) return;
  const next = parts(version)[0];
  if (next > parts(last)[0] && String(allowMajor ?? '').trim() !== String(next)) {
    throw new Error(`${version} would be a new major release after ${last}. ` +
      `Set repository variable RELEASE_ALLOW_MAJOR=${next} to allow`);
  }
}

export const runGit = (args) => execFileSync('git', args, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const args = process.argv.slice(2);
  if (args.length !== 2 || args[0] !== '--source' || !args[1]) {
    console.error('usage: node scripts/version.mjs --source <revision>');
    process.exit(2);
  }
  const ci = process.env.GITHUB_ACTIONS === 'true';
  try {
    const { tags, last, messages } = readRange(runGit, args[1]);
    const unconventional = [];
    const version = computeVersion(tags, messages, { onUnconventional: (s) => unconventional.push(s) });
    if (unconventional.length) {
      const note = `${unconventional.length} commit(s) since ${last ?? 'the start'} are not Conventional Commits and count as patches.`;
      console.error(ci ? `::notice::${note}` : note);
    }
    assertMajorAllowed({ version, last, allowMajor: process.env.RELEASE_ALLOW_MAJOR });
    console.log(`tag=${version}`);
  } catch (err) {
    console.error(ci ? `::error::${err.message}` : `version: ${err.message}`);
    process.exit(1);
  }
}
