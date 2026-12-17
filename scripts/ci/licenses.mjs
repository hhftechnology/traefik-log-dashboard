#!/usr/bin/env node
// Checks dependency licenses against scripts/ci/license-policy.json.
// Built-ins only.
//
//   pnpm licenses list --json > pnpm.json
//   go-licenses report --ignore <own module> ./... > go.csv
//   node scripts/ci/licenses.mjs [--policy FILE] [--exceptions FILE]
//        --pnpm LABEL=pnpm.json... --go LABEL=go.csv...
//
// A license is an SPDX expression: "A OR B" passes when either side is
// allowed, "A AND B" only when both are. Anything else, including an
// unknown license, fails with the package name.
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { applyExceptions, loadExceptions, report, today } from './exceptions.mjs';

const here = dirname(fileURLToPath(import.meta.url));

// Evaluates an SPDX expression against the allowed identifiers.
export function allowed(expression, allow) {
  const tokens = String(expression ?? '').match(/\(|\)|[^\s()]+/g) ?? [];
  let pos = 0;
  const peek = () => tokens[pos];
  const term = () => {
    const token = tokens[pos++];
    if (token === '(') {
      const value = or();
      if (tokens[pos++] !== ')') throw new Error('unbalanced');
      return value;
    }
    if (token === undefined || token === ')' || /^(AND|OR|WITH)$/i.test(token)) throw new Error('unexpected');
    if (peek()?.toUpperCase() === 'WITH') {
      pos += 1;
      return allow.has(`${token} WITH ${tokens[pos++]}`);
    }
    return allow.has(token);
  };
  const and = () => {
    let value = term();
    while (peek()?.toUpperCase() === 'AND') {
      pos += 1;
      value = term() && value;
    }
    return value;
  };
  const or = () => {
    let value = and();
    while (peek()?.toUpperCase() === 'OR') {
      pos += 1;
      value = and() || value;
    }
    return value;
  };
  try {
    const value = or();
    return pos === tokens.length && value;
  } catch {
    return false;
  }
}

const finding = (label, subject, license) => ({
  key: `${label}: ${subject} ${license}`,
  message: `${label}: ${subject} is licensed ${license}, which the policy does not allow`,
});

export function pnpmFindings(text, label, policy) {
  const allow = new Set(policy.allow);
  const found = [];
  const entries = Object.entries(JSON.parse(text));
  // An empty list means the tool read nothing, not that every license is fine.
  if (entries.length === 0) throw new Error(`${label}: the pnpm license list is empty`);
  for (const [license, packages] of entries) {
    if (allowed(license, allow)) continue;
    for (const pkg of packages) {
      for (const version of pkg.versions ?? [pkg.version]) {
        found.push(finding(label, `${pkg.name}@${version}`, license));
      }
    }
  }
  return found;
}

export function goFindings(text, label, policy) {
  const allow = new Set(policy.allow);
  const found = [];
  const lines = text.split('\n').filter((l) => l.trim());
  // go-licenses prints nothing, and exits 0, when it cannot find GOROOT.
  if (lines.length === 0) throw new Error(`${label}: the go-licenses report is empty`);
  for (const line of lines) {
    const fields = line.split(',');
    const pkg = fields[0].trim();
    const license = (fields.at(-1) ?? '').trim();
    if (policy.ownModules.some((prefix) => pkg === prefix || pkg.startsWith(`${prefix}/`))) continue;
    if (fields.length < 3 || !allowed(license, allow)) {
      found.push(finding(label, pkg, license || 'Unknown'));
    }
  }
  return found;
}

function main(argv) {
  let policyPath = join(here, 'license-policy.json');
  let exceptionsPath = join(here, 'security-exceptions.json');
  const inputs = [];
  for (let i = 0; i < argv.length; i += 2) {
    const [flag, value] = [argv[i], argv[i + 1]];
    if (flag === '--policy') policyPath = value;
    else if (flag === '--exceptions') exceptionsPath = value;
    else if (flag === '--pnpm' || flag === '--go') {
      const at = value?.indexOf('=') ?? -1;
      if (at < 1) throw new Error(`expected LABEL=FILE after ${flag}`);
      inputs.push([flag, value.slice(0, at), value.slice(at + 1)]);
    } else throw new Error(`unknown argument: ${flag}`);
  }
  if (inputs.length === 0) throw new Error('no license reports given');
  const policy = JSON.parse(readFileSync(policyPath, 'utf8'));
  const found = inputs.flatMap(([flag, label, file]) => {
    const text = readFileSync(file, 'utf8');
    return flag === '--pnpm' ? pnpmFindings(text, label, policy) : goFindings(text, label, policy);
  });
  const exceptions = existsSync(exceptionsPath) ? loadExceptions(exceptionsPath) : [];
  return report('licenses', applyExceptions('licenses', found, exceptions, today()));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    process.exitCode = main(process.argv.slice(2));
  } catch (error) {
    console.error(`::error::licenses: ${error.message}`);
    process.exitCode = 2;
  }
}
