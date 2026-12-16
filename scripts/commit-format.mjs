#!/usr/bin/env node
// The one definition of a commit subject and pull request title:
// type(scope)!: description, as the commit-msg hook (.githooks/commit-msg)
// checks it. The pull request title check uses it, and
// scripts/commit-format.test.mjs keeps it and the hook in step.
//
// The scope is any lower-case word, as in the hook. SCOPES is the list in
// the contributor rules; a title with another scope passes with a warning.
//
// Usage: node scripts/commit-format.mjs --check "<title>"
//        exit 0 valid, 1 invalid, 2 usage error.
import { pathToFileURL } from 'node:url';

export const TYPES = ['feat', 'fix', 'perf', 'refactor', 'test', 'docs', 'build', 'ci', 'chore', 'revert'];
export const SCOPES = [
  'agent', 'dashboard', 'server', 'cli', 'api', 'store', 'auth', 'ui', 'mobile',
  'deploy', 'release', 'deps', 'repo',
];
export const HEADER = new RegExp(`^(${TYPES.join('|')})(\\(([a-z0-9][a-z0-9-]*)\\))?(!)?: \\S.*$`);
// Subjects git writes itself. A pull request title may be a revert; the
// commit-msg hook also passes Merge subjects, which only git writes.
export const GIT_TITLE = /^(Revert|Reapply) .+/;

// Returns { ok, type, scope, breaking, warnings, error } for a title.
export function checkTitle(title) {
  const text = String(title ?? '');
  if (GIT_TITLE.test(text)) return { ok: true, warnings: [] };
  const m = HEADER.exec(text);
  if (!m) {
    return {
      ok: false,
      warnings: [],
      error: `the title must read type(scope): description, for example "fix(agent): handle ipv6 hosts". ` +
        `Types: ${TYPES.join(', ')}. The scope is optional and lower case; add ! for a breaking change.`,
    };
  }
  const [, type, , scope, bang] = m;
  const warnings = [];
  if (scope && !SCOPES.includes(scope)) {
    warnings.push(`the scope "${scope}" is not one of ${SCOPES.join(', ')}.`);
  }
  return { ok: true, type, scope, breaking: Boolean(bang), warnings };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [flag, title, ...rest] = process.argv.slice(2);
  if (flag !== '--check' || title === undefined || rest.length) {
    console.error('usage: node scripts/commit-format.mjs --check "<title>"');
    process.exit(2);
  }
  const result = checkTitle(title);
  const ci = process.env.GITHUB_ACTIONS === 'true';
  for (const w of result.warnings) console.log(ci ? `::warning::${w}` : `warning: ${w}`);
  if (!result.ok) {
    console.error(ci ? `::error::${result.error}` : result.error);
    process.exit(1);
  }
  console.log('The title follows the commit format.');
}
