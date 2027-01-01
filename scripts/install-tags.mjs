#!/usr/bin/env node
// The image tags written in the install files: the README's .env line, the
// Kubernetes manifests and the Helm chart. Releases publish their images as
// vX.Y.Z and nothing else (scripts/release.mjs), so a tag without the v, or
// one of a release that does not exist, leaves a new install with "manifest
// unknown". Node built-ins only; scripts/install-tags.test.mjs covers it.
//
// Usage: node scripts/install-tags.mjs               every tag reads vX.Y.Z and all agree
//        node scripts/install-tags.mjs --expect vX.Y.Z   and they name that release
//        node scripts/install-tags.mjs --set vX.Y.Z      write that release into the files
//        Exit 0 done, 1 refused, 2 usage error.
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const TAG = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;
const CHART = 'charts/traefik-log-dashboard/Chart.yaml';

// Each pattern captures what comes before the tag and the tag itself; count
// is how often it has to be there, so a reworded line cannot drop out of the
// check unseen. bare: the chart's own version, which Helm wants without the v.
const PINS = [
  { file: 'README.md', pattern: /(TLD_IMAGE_TAG=)([^\s\\'"]+)/g, count: 1 },
  { file: 'k8s/kustomization.yaml', pattern: /(newTag: ")([^"]*)/g, count: 2 },
  { file: 'k8s/agent-deployment.yaml', pattern: /(image: hhftechnology\/traefik-log-dashboard-agent:)(\S+)/g, count: 1 },
  { file: 'k8s/dashboard-deployment.yaml', pattern: /(image: hhftechnology\/traefik-log-dashboard:)(\S+)/g, count: 1 },
  { file: CHART, pattern: /(^appVersion: ")([^"]*)/gm, count: 1 },
  { file: CHART, pattern: /(^version: )(\S+)/gm, count: 1, bare: true },
];

// Files that only give an example of a tag.
const EXAMPLES = ['compose.env.example', 'docker-compose.yml', 'charts/traefik-log-dashboard/values.schema.json'];
const BARE_EXAMPLE = /(?:such as|for example) \d+\.\d+\.\d+/g;

// The problems in the files read returns, as text; none when they are right.
export function problems(read, expected) {
  const found = [];
  const seen = new Set();
  for (const { file, pattern, count, bare } of PINS) {
    const tags = [...read(file).matchAll(pattern)].map((m) => m[2]);
    if (tags.length !== count) found.push(`${file}: expected ${count} image tag(s) for ${pattern}, found ${tags.length}`);
    for (const written of tags) {
      const tag = bare ? `v${written}` : written;
      if (!TAG.test(tag)) found.push(`${file}: "${written}" is not ${bare ? 'X.Y.Z' : 'vX.Y.Z, the only form releases are published as'}`);
      else if (expected && tag !== expected) found.push(`${file}: "${written}" is not the release ${expected}`);
      else seen.add(tag);
    }
  }
  if (seen.size > 1) found.push(`the install files name different releases: ${[...seen].join(', ')}`);
  for (const file of EXAMPLES) {
    for (const [text] of read(file).matchAll(BARE_EXAMPLE)) found.push(`${file}: "${text}" names a tag without its v`);
  }
  return found;
}

export function setTags(read, write, tag) {
  for (const { file, pattern, bare } of PINS) {
    write(file, read(file).replace(pattern, (_, before) => `${before}${bare ? tag.slice(1) : tag}`));
  }
}

function main(args) {
  const [mode, tag] = args;
  if (args.length && (args.length !== 2 || !['--expect', '--set'].includes(mode) || !TAG.test(tag))) {
    console.error('usage: install-tags.mjs [--expect vX.Y.Z | --set vX.Y.Z]');
    return 2;
  }
  const root = fileURLToPath(new URL('..', import.meta.url));
  const read = (file) => readFileSync(join(root, file), 'utf8');
  if (mode === '--set') setTags(read, (file, text) => writeFileSync(join(root, file), text), tag);
  const found = problems(read, tag);
  for (const problem of found) console.error(`install-tags: ${problem}`);
  if (!found.length) console.log(`install-tags: the install files agree${tag ? ` on ${tag}` : ''}`);
  return found.length ? 1 : 0;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) process.exitCode = main(process.argv.slice(2));
