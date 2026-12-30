#!/usr/bin/env node
// Checks the GitHub Actions workflows for what may run and what may write.
// Line based, Node built-ins only. A finding fails the check:
//   - an action or reusable workflow that is not pinned to a 40-character
//     commit SHA with a version comment ("@<sha> # vX.Y.Z"); local ./ paths,
//     docker:// images pinned by digest and the repository owner's own shared
//     workflows (OWN_SHARED below) are allowed
//   - the pull_request_target or workflow_run trigger
//   - git push, git tag, or a writing gh api call (-X/--method POST, PATCH,
//     PUT or DELETE) outside the jobs in RELEASE_JOBS
//   - write-all, or contents: write or packages: write anywhere but in the
//     jobs in WRITE_JOBS (never at the top level); in a workflow that a pull
//     request starts, a dev candidate job also needs its push-only if:
//   - a reference to secrets in a workflow that a pull request starts,
//     except in the dev candidate jobs (PUBLISH_JOBS below) when their if:
//     runs them only on a push to dev-dashboard
//
// Usage: node scripts/ci/workflow-policy.mjs [file or directory...]
//        (default .github/workflows). Exit 0 clean, 1 findings, 2 usage error.
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

// Jobs that publish or release, and so may write to the repository or the
// registry. candidate, cli-dist and publish-dev build and publish the dev
// candidate (main.yml); release is the v4 promotion; tag is today's
// release.yml job, which leaves this list when the release packet replaces
// it.
export const WRITE_JOBS = ['candidate', 'cli-dist', 'publish-dev', 'release', 'tag'];
// The dev candidate jobs, which may read a secret in a workflow that a pull
// request also starts, but only when their if: runs them on a push to
// dev-dashboard alone.
export const PUBLISH_JOBS = ['candidate', 'cli-dist', 'publish-dev'];
const PUSH_ONLY = /github\.event_name == 'push'/;
const DEV_ONLY = /github\.ref == 'refs\/heads\/dev-dashboard'/;
// Jobs whose documented release step may create a tag or call a writing API.
export const RELEASE_JOBS = ['release', 'tag'];
// The owner's shared workflows, followed on their branch on purpose so every
// repository picks up a fix at once (forum-sync.yml).
export const OWN_SHARED = /^hhftechnology\/\.github\/\.github\/workflows\/[\w.-]+\.ya?ml@[\w.-]+$/;

const PINNED = /^[\w.-]+\/[\w./-]+@[0-9a-f]{40} # v\d+(\.\d+){0,2}\S*$/;
const DIGEST = /^docker:\/\/\S+@sha256:[0-9a-f]{64}$/;
const WRITE_CMD = /\bgit\s+(push|tag)\b|\bgh\s+api\b.*(-X|--method)\s*['"]?(POST|PATCH|PUT|DELETE)\b/;
const SECRET = /\bsecrets\s*(\.|\[)|toJSON\(\s*secrets|secrets:\s*inherit/;

// Strips a comment that starts at a space-preceded # outside quotes.
function code(line) {
  let quote = '';
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (quote) {
      if (c === quote) quote = '';
    } else if (c === '"' || c === "'") {
      quote = c;
    } else if (c === '#' && (i === 0 || /\s/.test(line[i - 1]))) {
      return line.slice(0, i).trimEnd();
    }
  }
  return line;
}

const indent = (line) => line.length - line.trimStart().length;

// The if: of each job (the line at four spaces under the job's key), '' when
// it has none. A condition continued over more lines is read as its first
// line only, so a publishing job must keep its condition on one line.
function conditions(lines) {
  const found = {};
  let job = '';
  let inJobs = false;
  for (const raw of lines) {
    const l = code(raw);
    if (!l.trim()) continue;
    if (indent(l) === 0) {
      inJobs = /^jobs:/.test(l);
      job = '';
    } else if (inJobs && indent(l) === 2 && /^ {2}[\w-]+:$/.test(l)) {
      job = l.trim().slice(0, -1);
      found[job] = '';
    } else if (job && /^ {4}if:/.test(l)) {
      found[job] = l.replace(/^ {4}if:\s*/, '');
    }
  }
  return found;
}

// The triggers of a workflow: the keys under on:, or an inline value or list.
function triggersOf(lines) {
  const triggers = new Set();
  const at = lines.findIndex((l) => /^(on|"on"|'on'):/.test(l));
  if (at === -1) return { triggers, at };
  const inline = code(lines[at]).replace(/^\S+:\s*/, '');
  for (const t of inline.replace(/[[\]]/g, '').split(',')) if (t.trim()) triggers.add(t.trim());
  for (let i = at + 1; i < lines.length; i++) {
    const l = code(lines[i]);
    if (!l.trim()) continue;
    if (indent(l) === 0) break;
    const key = /^ {2}([\w-]+):/.exec(l);
    const item = /^ {2}- ([\w-]+)/.exec(l);
    if (key) triggers.add(key[1]);
    if (item) triggers.add(item[1]);
  }
  return { triggers, at };
}

export function checkWorkflow(file, text) {
  const findings = [];
  const add = (n, message) => findings.push(`${file}:${n}: ${message}`);
  const lines = text.split('\n');

  const { triggers, at } = triggersOf(lines);
  for (const bad of ['pull_request_target', 'workflow_run']) {
    if (triggers.has(bad)) add(at + 1, `uses the ${bad} trigger`);
  }
  const fromPullRequest = triggers.has('pull_request');
  const ifs = conditions(lines);
  const pushOnly = (name) => PUBLISH_JOBS.includes(name) && PUSH_ONLY.test(ifs[name] ?? '') && DEV_ONLY.test(ifs[name] ?? '');

  let job = ''; // the job a line belongs to, '' outside jobs:
  let inJobs = false;
  let permsIndent = -1; // indent of an open permissions: block
  for (let i = 0; i < lines.length; i++) {
    const n = i + 1;
    const l = code(lines[i]);
    if (!l.trim()) continue;
    const ind = indent(l);

    if (ind === 0) {
      inJobs = /^jobs:/.test(l);
      job = '';
    } else if (inJobs && ind === 2 && /^ {2}[\w-]+:$/.test(l)) {
      job = l.trim().slice(0, -1);
    }
    if (permsIndent !== -1 && ind <= permsIndent) permsIndent = -1;

    const where = job ? `job ${job}` : 'the top level';
    // A dev candidate job in a workflow that a pull request starts may only
    // write when its if: keeps it to a push to dev-dashboard.
    const mayWrite = WRITE_JOBS.includes(job) && (!fromPullRequest || !PUBLISH_JOBS.includes(job) || pushOnly(job));
    const perms = /^\s*permissions:\s*(.*)$/.exec(l);
    if (perms) {
      const value = perms[1].trim();
      if (value === '') permsIndent = ind;
      if (/write-all/.test(value)) add(n, `${where} asks for write-all`);
      for (const scope of ['contents', 'packages']) {
        if (new RegExp(`\\b${scope}:\\s*write\\b`).test(value) && !mayWrite) {
          add(n, `${where} asks for ${scope}: write`);
        }
      }
    } else if (permsIndent !== -1) {
      const m = /^\s*(contents|packages):\s*write\b/.exec(l);
      if (m && !mayWrite) add(n, `${where} asks for ${m[1]}: write`);
    }

    const uses = /^\s*(?:- )?uses:\s*(.+)$/.exec(lines[i]);
    if (uses) {
      const full = uses[1].trim();
      const ref = code(full).replace(/^(['"])(.*)\1$/, '$2');
      if (!ref.startsWith('./') && !DIGEST.test(ref) && !OWN_SHARED.test(ref) && !PINNED.test(full)) {
        add(n, `${ref} is not pinned to a commit SHA with a version comment`);
      }
    }

    if (WRITE_CMD.test(l) && !RELEASE_JOBS.includes(job)) {
      add(n, `${where} pushes, tags or writes through the API`);
    }
    if (fromPullRequest && SECRET.test(l) && !pushOnly(job)) {
      add(n, `${where} reads a secret in a workflow that a pull request starts`);
    }
  }
  return findings;
}

function workflowFiles(paths) {
  const out = [];
  for (const p of paths) {
    if (statSync(p).isDirectory()) {
      for (const f of readdirSync(p).sort()) if (/\.ya?ml$/.test(f)) out.push(join(p, f));
    } else {
      out.push(p);
    }
  }
  return out;
}

export function checkPaths(paths) {
  return workflowFiles(paths).flatMap((f) => checkWorkflow(f, readFileSync(f, 'utf8')));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const args = process.argv.slice(2);
  let findings;
  try {
    findings = checkPaths(args.length ? args : ['.github/workflows']);
  } catch (err) {
    console.error(`workflow-policy: ${err.message}`);
    process.exit(2);
  }
  for (const f of findings) console.error(f);
  if (findings.length) {
    console.error(`workflow-policy: ${findings.length} finding(s).`);
    process.exit(1);
  }
  console.log('workflow-policy: every workflow is clean.');
}
