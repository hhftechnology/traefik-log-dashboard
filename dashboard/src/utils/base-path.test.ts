import { describe, expect, it } from 'vitest';
import { normalizeBasePath, safeNext, withBasePath } from './base-path';

describe('normalizeBasePath', () => {
  it.each([
    [undefined, ''],
    ['', ''],
    ['/', ''],
    ['./', ''],
    ['/tld', '/tld'],
    ['/tld/', '/tld'],
    ['tld', '/tld'],
    ['/a/b//', '/a/b'],
  ])('%s -> %s', (raw, want) => {
    expect(normalizeBasePath(raw)).toBe(want);
  });
});

describe('safeNext', () => {
  it('keeps an app path with its query', () => {
    expect(safeNext('/settings/agents?tab=1')).toBe('/settings/agents?tab=1');
  });

  it.each([
    undefined,
    '',
    'dashboard',
    '//evil.example/x',
    'https://evil.example/',
    '/\\evil.example',
    '/sign-in',
    '/sign-in?next=/sign-in',
    '/setup',
    '/a\nb',
    `/${'x'.repeat(600)}`,
  ])('refuses %j', (next) => {
    expect(safeNext(next)).toBe('/dashboard');
  });
});

describe('withBasePath', () => {
  it.each([
    ['/api/v1/agents', '', '/api/v1/agents'],
    ['api/v1/agents', '', '/api/v1/agents'],
    ['/api/v1/agents?x=1', '/tld', '/tld/api/v1/agents?x=1'],
    ['/tld/api/v1/agents', '/tld', '/tld/api/v1/agents'],
    ['/tld', '/tld', '/tld'],
    ['/tldx/api', '/tld', '/tld/tldx/api'],
  ])('%s under %j -> %s', (input, base, want) => {
    expect(withBasePath(input, base)).toBe(want);
  });
});
