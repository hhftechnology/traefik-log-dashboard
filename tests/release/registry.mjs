#!/usr/bin/env node
// Registry helpers for the release rehearsal (tests/release/rehearse.sh).
// Talks to the local rehearsal registries over the Registry HTTP API only:
// every address must be localhost or 127.0.0.1, so nothing here can reach
// Docker Hub or GHCR.
//
//   node registry.mjs candidate <host> <repo> <tag> <seed> <platform,...>
//       pushes a small synthetic image index for the platforms, with an
//       attestation manifest per platform as a dev build has, and prints its
//       digest. The same seed always gives the same digest.
//   node registry.mjs tag <host> <repo> <tag>
//       prints the digest the tag points to, or "none"
//   node registry.mjs untag <host> <repo> <tag>
//       removes a tag (the registry keeps the image)
//
// Node built-ins only.
import { createHash } from 'node:crypto';
import { gzipSync } from 'node:zlib';
import { pathToFileURL } from 'node:url';

const INDEX = 'application/vnd.oci.image.index.v1+json';
const MANIFEST = 'application/vnd.oci.image.manifest.v1+json';
const CONFIG = 'application/vnd.oci.image.config.v1+json';
const LAYER = 'application/vnd.oci.image.layer.v1.tar+gzip';
const ACCEPT = [INDEX, MANIFEST, 'application/vnd.docker.distribution.manifest.list.v2+json',
  'application/vnd.docker.distribution.manifest.v2+json'].join(', ');

const sha = (buf) => `sha256:${createHash('sha256').update(buf).digest('hex')}`;

function base(host) {
  if (!/^(localhost|127\.0\.0\.1):\d+$/.test(host)) throw new Error(`${host} is not a local rehearsal registry`);
  return `http://${host}/v2`;
}

// One file in a tar archive, with fixed owner and time so the bytes repeat.
function tar(name, content) {
  const body = Buffer.from(content);
  const header = Buffer.alloc(512, 0);
  const put = (text, at, len) => header.write(text, at, len, 'ascii');
  put(name, 0, 100);
  put('0000644\0', 100, 8);
  put('0000000\0', 108, 8);
  put('0000000\0', 116, 8);
  put(`${body.length.toString(8).padStart(11, '0')}\0`, 124, 12);
  put('00000000000\0', 136, 12);
  put('        ', 148, 8);
  put('0', 156, 1);
  put('ustar\0', 257, 6);
  put('00', 263, 2);
  let sum = 0;
  for (const b of header) sum += b;
  put(`${sum.toString(8).padStart(6, '0')}\0 `, 148, 8);
  const pad = Buffer.alloc((512 - (body.length % 512)) % 512, 0);
  return Buffer.concat([header, body, pad, Buffer.alloc(1024, 0)]);
}

async function pushBlob(host, repo, buf) {
  const digest = sha(buf);
  const head = await fetch(`${base(host)}/${repo}/blobs/${digest}`, { method: 'HEAD' });
  if (head.ok) return digest;
  const start = await fetch(`${base(host)}/${repo}/blobs/uploads/`, { method: 'POST' });
  if (start.status !== 202) throw new Error(`blob upload to ${host}/${repo} refused: ${start.status}`);
  const location = new URL(start.headers.get('location'), `http://${host}`);
  location.searchParams.set('digest', digest);
  const put = await fetch(location, { method: 'PUT', body: buf, headers: { 'content-type': 'application/octet-stream' } });
  if (put.status !== 201) throw new Error(`blob ${digest} to ${host}/${repo} refused: ${put.status}`);
  return digest;
}

async function pushManifest(host, repo, ref, type, buf) {
  const res = await fetch(`${base(host)}/${repo}/manifests/${ref}`, { method: 'PUT', body: buf, headers: { 'content-type': type } });
  if (res.status !== 201) throw new Error(`manifest ${ref} to ${host}/${repo} refused: ${res.status} ${await res.text()}`);
  return sha(buf);
}

function parsePlatform(p) {
  const [os, architecture, variant] = p.split('/');
  return variant ? { architecture, os, variant } : { architecture, os };
}

// Pushes an image index with one tiny image per platform; returns its digest.
export async function pushCandidate(host, repo, tag, seed, platforms) {
  const entries = [];
  for (const p of platforms) {
    const platform = parsePlatform(p);
    const raw = tar('rehearsal.txt', `${repo} ${seed} ${p}\n`);
    const layer = gzipSync(raw, { level: 9 });
    const config = Buffer.from(JSON.stringify({
      architecture: platform.architecture, os: platform.os, ...(platform.variant ? { variant: platform.variant } : {}),
      config: { Labels: { 'tld-v4-test': 'release-rehearsal', 'rehearsal.seed': String(seed) } },
      rootfs: { type: 'layers', diff_ids: [sha(raw)] },
      created: '2026-01-01T00:00:00Z',
    }));
    const manifest = Buffer.from(JSON.stringify({
      schemaVersion: 2, mediaType: MANIFEST,
      config: { mediaType: CONFIG, digest: await pushBlob(host, repo, config), size: config.length },
      layers: [{ mediaType: LAYER, digest: await pushBlob(host, repo, layer), size: layer.length }],
    }));
    const digest = await pushManifest(host, repo, sha(manifest), MANIFEST, manifest);
    entries.push({ mediaType: MANIFEST, digest, size: manifest.length, platform });
    // The attestation manifest a build with provenance adds, as unknown/unknown.
    const statement = Buffer.from(JSON.stringify({ _type: 'https://in-toto.io/Statement/v0.1', subject: [{ digest: { sha256: digest.slice(7) } }], seed }));
    const attConfig = Buffer.from(JSON.stringify({ architecture: 'unknown', os: 'unknown', config: {}, rootfs: { type: 'layers', diff_ids: [sha(statement)] } }));
    const att = Buffer.from(JSON.stringify({
      schemaVersion: 2, mediaType: MANIFEST,
      config: { mediaType: CONFIG, digest: await pushBlob(host, repo, attConfig), size: attConfig.length },
      layers: [{
        mediaType: 'application/vnd.in-toto+json', digest: await pushBlob(host, repo, statement), size: statement.length,
        annotations: { 'in-toto.io/predicate-type': 'https://slsa.dev/provenance/v0.2' },
      }],
    }));
    const attDigest = await pushManifest(host, repo, sha(att), MANIFEST, att);
    entries.push({
      mediaType: MANIFEST, digest: attDigest, size: att.length, platform: { architecture: 'unknown', os: 'unknown' },
      annotations: { 'vnd.docker.reference.digest': digest, 'vnd.docker.reference.type': 'attestation-manifest' },
    });
  }
  // Images first, then their attestations, as buildx orders them.
  const ordered = [...entries.filter((e) => !e.annotations), ...entries.filter((e) => e.annotations)];
  const index = Buffer.from(JSON.stringify({ schemaVersion: 2, mediaType: INDEX, manifests: ordered }));
  await pushManifest(host, repo, sha(index), INDEX, index);
  if (tag) await pushManifest(host, repo, tag, INDEX, index);
  return sha(index);
}

// The digest a tag points to, or null.
export async function tagDigest(host, repo, tag) {
  const res = await fetch(`${base(host)}/${repo}/manifests/${tag}`, { method: 'HEAD', headers: { accept: ACCEPT } });
  if (res.status === 404) return null;
  if (!res.ok) throw new Error(`${host}/${repo}:${tag}: ${res.status}`);
  return res.headers.get('docker-content-digest');
}

// Removes a tag only; the image and its other tags stay.
export async function untag(host, repo, tag) {
  const res = await fetch(`${base(host)}/${repo}/manifests/${tag}`, { method: 'DELETE' });
  if (res.status !== 202 && res.status !== 404) throw new Error(`untag ${host}/${repo}:${tag}: ${res.status} ${await res.text()}`);
  return res.status === 202;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [cmd, ...a] = process.argv.slice(2);
  try {
    if (cmd === 'candidate' && a.length === 5) {
      console.log(await pushCandidate(a[0], a[1], a[2], a[3], a[4].split(',')));
    } else if (cmd === 'tag' && a.length === 3) {
      console.log((await tagDigest(a[0], a[1], a[2])) ?? 'none');
    } else if (cmd === 'untag' && a.length === 3) {
      console.log((await untag(a[0], a[1], a[2])) ? 'removed' : 'absent');
    } else {
      console.error('usage: registry.mjs candidate <host> <repo> <tag> <seed> <platforms> | tag <host> <repo> <tag> | untag <host> <repo> <tag>');
      process.exit(2);
    }
  } catch (err) {
    console.error(`registry: ${err.message}`);
    process.exit(1);
  }
}
