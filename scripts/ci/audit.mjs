#!/usr/bin/env node
// Fails on any high or critical advisory in pnpm audit reports.
// Built-ins only.
//
//   pnpm audit --json > report.json   (exits 1 when it finds anything)
//   node scripts/ci/audit.mjs [--exceptions FILE] LABEL=report.json...
//
// A report that is not an audit result (a registry error, an empty file)
// fails, so an unreachable registry never reads as a clean audit.
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { applyExceptions, loadExceptions, report, today } from './exceptions.mjs';

const BLOCKING = new Set(['high', 'critical']);

export function auditFindings(text, label) {
  let data;
  try {
    data = JSON.parse(text);
  } catch {
    throw new Error(`${label}: the audit report is not JSON`);
  }
  if (!data || typeof data.advisories !== 'object' || typeof data.metadata?.vulnerabilities !== 'object') {
    throw new Error(`${label}: the audit report has no advisories and metadata`);
  }
  const found = [];
  for (const advisory of Object.values(data.advisories)) {
    const severity = String(advisory.severity ?? 'unknown').toLowerCase();
    if (!BLOCKING.has(severity) && severity !== 'unknown') continue;
    const id = advisory.github_advisory_id || advisory.url || String(advisory.id);
    const versions = new Set((advisory.findings ?? []).map((f) => f.version));
    if (versions.size === 0) versions.add('unknown');
    for (const version of versions) {
      const key = `${label}: ${id} ${advisory.module_name}@${version}`;
      found.push({ key, message: `${key} (${severity}) ${advisory.title ?? ''}`.trim() });
    }
  }
  return found;
}

function main(argv) {
  let exceptionsPath = join(dirname(fileURLToPath(import.meta.url)), 'security-exceptions.json');
  const reports = [];
  for (let i = 0; i < argv.length; i += 1) {
    if (argv[i] === '--exceptions') {
      exceptionsPath = argv[i + 1];
      i += 1;
    } else {
      const at = argv[i].indexOf('=');
      if (at < 1) throw new Error(`expected LABEL=FILE, got ${argv[i]}`);
      reports.push([argv[i].slice(0, at), argv[i].slice(at + 1)]);
    }
  }
  if (reports.length === 0) throw new Error('no audit reports given');
  const found = reports.flatMap(([label, file]) => auditFindings(readFileSync(file, 'utf8'), label));
  const exceptions = existsSync(exceptionsPath) ? loadExceptions(exceptionsPath) : [];
  return report('audit', applyExceptions('audit', found, exceptions, today()));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    process.exitCode = main(process.argv.slice(2));
  } catch (error) {
    console.error(`::error::audit: ${error.message}`);
    process.exitCode = 2;
  }
}
