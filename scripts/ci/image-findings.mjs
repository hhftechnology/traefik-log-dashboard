#!/usr/bin/env node
// Decides whether an image scan passes: every vulnerability in Trivy's JSON
// report fails unless scripts/ci/security-exceptions.json lists it, for
// that image, with an expiry date. Built-ins only.
//
//   node scripts/ci/image-findings.mjs [--exceptions FILE] IMAGE REPORT.json
//
// IMAGE is the image's name without its platform (agent, dashboard), so one
// entry covers that image on every platform. The key of a finding is
// "IMAGE: VULNERABILITY-ID PACKAGE@VERSION", as the failure line prints it.
// An entry for IMAGE that matches no finding in the report fails, so a
// fixed finding has to be taken out. A report that is not a Trivy result
// fails.
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { applyExceptions, loadExceptions, report, today } from './exceptions.mjs';

export function imageFindings(text, image) {
  let data;
  try {
    data = JSON.parse(text);
  } catch {
    throw new Error(`${image}: the scan report is not JSON`);
  }
  if (!data || !Array.isArray(data.Results ?? [])) {
    throw new Error(`${image}: the scan report has no Results list`);
  }
  const found = new Map();
  for (const result of data.Results ?? []) {
    for (const v of result.Vulnerabilities ?? []) {
      const key = `${image}: ${v.VulnerabilityID} ${v.PkgName}@${v.InstalledVersion}`;
      if (found.has(key)) continue;
      const where = v.PkgPath || result.Target;
      found.set(key, {
        key,
        message: `${key} (${v.Severity}) in ${where}; fixed in ${v.FixedVersion || 'no release yet'}`,
      });
    }
  }
  return [...found.values()];
}

// Only the entries for this image take part, so another image's entries
// are not reported as unused.
export function imageExceptions(exceptions, image) {
  return exceptions.filter((e) => e?.check !== 'images' || String(e.key ?? '').startsWith(`${image}: `));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2);
  let exceptionsPath = join(dirname(fileURLToPath(import.meta.url)), 'security-exceptions.json');
  if (args[0] === '--exceptions') {
    exceptionsPath = args[1];
    args.splice(0, 2);
  }
  if (args.length !== 2) {
    console.error('usage: image-findings.mjs [--exceptions FILE] IMAGE REPORT.json');
    process.exit(2);
  }
  const [image, path] = args;
  try {
    const findings = imageFindings(readFileSync(path, 'utf8'), image);
    const exceptions = imageExceptions(loadExceptions(exceptionsPath), image);
    process.exit(report(`scan ${image}`, applyExceptions('images', findings, exceptions, today())));
  } catch (error) {
    console.log(`::error::${error.message}`);
    process.exit(2);
  }
}
