#!/usr/bin/env node
// Prints the version a dev build of a revision would get, for maintainers:
// {"last","source","commits","version"}. Uses the same functions as the dev
// build (scripts/version.mjs) but does not apply the major-release guard.
// Fetch the tags first (git fetch --tags origin).
//
// Usage: node scripts/print-version.mjs <source-ref>
//        e.g. node scripts/print-version.mjs origin/dev-dashboard
import { computeVersion, readRange, runGit } from './version.mjs';

const args = process.argv.slice(2);
if (args.length !== 1 || !args[0]) {
  console.error('usage: node scripts/print-version.mjs <source-ref>');
  process.exit(2);
}
try {
  const source = runGit(['rev-parse', '--verify', `${args[0]}^{commit}`]).trim();
  const { tags, last, messages } = readRange(runGit, source);
  const version = computeVersion(tags, messages, { onUnconventional: () => {} });
  console.log(JSON.stringify({ last, source, commits: messages.length, version }));
} catch (err) {
  console.error(`print-version: ${err.message}`);
  process.exit(1);
}
