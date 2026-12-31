import { readFileSync } from 'node:fs';
import path from 'node:path';
import { expect, it } from 'vitest';
import { MARK_PATHS } from './brand-mark-paths';

it('draws the same mark in the app and in the browser tab', () => {
  const favicon = readFileSync(path.join(process.cwd(), 'public', 'favicon.svg'), 'utf8');
  const drawn = [...favicon.matchAll(/ d="([^"]+)"/g)].map((m) => m[1]);
  expect(drawn.sort()).toEqual(MARK_PATHS.map((p) => p.d).sort());
});
