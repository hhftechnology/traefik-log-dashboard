// The generated country outline sprite matches its manifest (T18.4): the
// sprite's size and SHA-256, one symbol per listed code, codes upper-case
// ISO alpha-2, and the pinned Natural Earth source. scripts/build-outlines.mjs
// --verify rebuilds both files from the pinned data; this test needs none.
import { createHash } from 'node:crypto';
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import manifest from '@/assets/country-outlines.manifest.json';
import { hasCountryOutline } from './outline-sprite';

const sprite = readFileSync(path.resolve(__dirname, '../../assets/country-outlines.svg'), 'utf8');

describe('country outline sprite', () => {
  it('matches the manifest byte for byte', () => {
    expect(Buffer.byteLength(sprite)).toBe(manifest.sprite.bytes);
    expect(createHash('sha256').update(sprite).digest('hex')).toBe(manifest.sprite.sha256);
  });

  it('has one symbol for each listed code and nothing else', () => {
    const ids = [...sprite.matchAll(/<symbol id="cc-([^"]+)"/g)].map((m) => m[1]);
    expect(ids).toEqual(manifest.codes);
    expect(new Set(ids).size).toBe(ids.length);
    expect(ids.every((c) => /^[A-Z]{2}$/.test(c))).toBe(true);
    expect([...ids].sort()).toEqual(ids);
  });

  it('records the pinned public-domain source', () => {
    expect(manifest.source.commit).toBe('f1890d9f152c896d250a77557a5751a93d494776');
    expect(manifest.source.tag).toBe('v5.1.2');
    expect(manifest.source.license).toMatch(/^Public domain/);
    expect(manifest.skipped).toEqual(['CYN', 'SOL']);
  });

  it('knows only listed codes', () => {
    expect(hasCountryOutline('DE')).toBe(true);
    expect(hasCountryOutline('XK')).toBe(true);
    expect(hasCountryOutline('XX')).toBe(false);
    expect(hasCountryOutline('de')).toBe(false);
    expect(hasCountryOutline(null)).toBe(false);
  });
});
