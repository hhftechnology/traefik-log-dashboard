// The log table's link to the shared selection (D#184): every selected part
// must match, an unknown country never matches, and no selection means no test.
import { describe, expect, it } from 'vitest';
import type { TraefikLog } from '@/utils/types';
import { selectionMatcher } from './selection-match';

const log = (over: Partial<TraefikLog>) => ({ ServiceName: 'app@docker', StartUTC: '2026-01-02T03:04:05.000Z', ...over }) as TraefikLog;
const countries: Record<string, string> = { '203.0.113.10': 'FR' };
const countryOf = (l: TraefikLog) => countries[l.ClientHost] ?? null;

describe('selectionMatcher', () => {
  it('is null when nothing is selected', () => {
    expect(selectionMatcher({ country: null, service: null, bucket: null }, countryOf)).toBeNull();
  });

  it('matches the service, the country and the bucket together', () => {
    const start = Date.parse('2026-01-02T03:04:00.000Z');
    const match = selectionMatcher({ service: 'app@docker', country: 'FR', bucket: { start, stepMs: 60_000 } }, countryOf)!;
    expect(match(log({ ClientHost: '203.0.113.10' }))).toBe(true);
    expect(match(log({ ClientHost: '203.0.113.10', ServiceName: 'api@docker' }))).toBe(false);
    expect(match(log({ ClientHost: '198.51.100.7' }))).toBe(false);
    expect(match(log({ ClientHost: '203.0.113.10', StartUTC: '2026-01-02T03:05:00.000Z' }))).toBe(false);
  });

  it('never matches a record with an unreadable time when a bucket is selected', () => {
    const match = selectionMatcher({ service: null, country: null, bucket: { start: 0, stepMs: 1 } }, countryOf)!;
    expect(match(log({ StartUTC: 'not a time', StartLocal: '' }))).toBe(false);
  });
});
