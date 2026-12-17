// Owner-approved exceptions for the dependency and image checks (floors,
// audit, licenses, images). Built-ins only.
//
// scripts/ci/security-exceptions.json holds a list of entries:
//   { "check": "floors" | "audit" | "licenses" | "images",
//     "key": the exact key the check prints for one finding,
//     "expires": "YYYY-MM-DD",
//     "approvedBy": the owner who accepted it, or "" while it waits,
//     "until": the change expected to remove it }
//
// A finding with a matching entry is reported but does not fail. An entry
// fails the check when it has expired, when it is malformed, or when it no
// longer matches any finding, so a fixed finding has to be taken out.
import { readFileSync } from 'node:fs';

const DATE = /^\d{4}-\d{2}-\d{2}$/;

// A calendar date written as YYYY-MM-DD, so that 2027-99-99 is refused.
export function isDate(value) {
  if (typeof value !== 'string' || !DATE.test(value)) {
    return false;
  }
  const time = Date.parse(`${value}T00:00:00Z`);
  return !Number.isNaN(time) && new Date(time).toISOString().slice(0, 10) === value;
}

export function loadExceptions(path) {
  const data = JSON.parse(readFileSync(path, 'utf8'));
  if (!data || !Array.isArray(data.exceptions)) {
    throw new Error(`${path}: expected an object with an exceptions list`);
  }
  return data.exceptions;
}

// findings: [{ key, message }]. today: YYYY-MM-DD.
// Returns { failures: [text], excepted: [text] }.
export function applyExceptions(check, findings, exceptions, today) {
  const failures = [];
  const excepted = [];
  const entries = new Map();
  for (const entry of exceptions.filter((e) => e && e.check === check)) {
    if (typeof entry.key !== 'string' || !entry.key || !isDate(entry.expires)
        || typeof entry.until !== 'string' || typeof entry.approvedBy !== 'string') {
      failures.push(`malformed exception: ${JSON.stringify(entry)}`);
      continue;
    }
    if (entries.has(entry.key)) {
      failures.push(`duplicate exception: ${entry.key}`);
      continue;
    }
    entries.set(entry.key, entry);
  }
  const used = new Set();
  for (const finding of findings) {
    const entry = entries.get(finding.key);
    if (!entry) {
      failures.push(finding.message);
    } else if (entry.expires < today) {
      used.add(finding.key);
      failures.push(`${finding.message} (exception expired on ${entry.expires})`);
    } else {
      used.add(finding.key);
      const state = entry.approvedBy ? `approved by ${entry.approvedBy}` : 'awaiting owner approval';
      excepted.push(`${finding.message} (excepted until ${entry.expires}, ${state}, removed by ${entry.until})`);
    }
  }
  for (const key of entries.keys()) {
    if (!used.has(key)) {
      failures.push(`exception matches no finding and must be removed: ${key}`);
    }
  }
  return { failures, excepted };
}

export function today() {
  return new Date().toISOString().slice(0, 10);
}

// Prints the result of one check and returns its exit code.
export function report(name, result) {
  for (const line of result.excepted) {
    console.log(`${name}: ${line}`);
  }
  for (const line of result.failures) {
    console.log(`::error::${name}: ${line}`);
  }
  if (result.failures.length === 0) {
    console.log(`${name}: passed (${result.excepted.length} excepted)`);
    return 0;
  }
  return 1;
}
