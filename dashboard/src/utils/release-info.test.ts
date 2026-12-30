// The release card's arithmetic and text, against the T23.2 contract
// fixtures: version rows, safety warnings, check notices, cooldown, the
// release link check and the commands offered for copying. Also keeps the
// browser tests' copies of the fixtures (src/test/release-fixtures.ts) equal
// to api/fixtures.
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import * as copies from '@/test/release-fixtures';
import { NOW, checksOff, missingValues, staleAfterFailure, valid } from '@/test/release-fixtures';
import {
  age,
  checkNotice,
  cooldownLeft,
  releaseLink,
  safetyWarnings,
  upgradeCommands,
  versionRows,
  waitText,
} from './release-info';

const fixturesDir = join(dirname(fileURLToPath(import.meta.url)), '..', '..', '..', 'api', 'fixtures');

describe('release fixture copies', () => {
  for (const [name, file] of Object.entries(copies.COPIED_FIXTURES)) {
    it(`${name} equals api/fixtures/${file}.json`, () => {
      const fixture = JSON.parse(readFileSync(join(fixturesDir, `${file}.json`), 'utf8')) as { response: { body: unknown } };
      expect((copies as unknown as Record<string, unknown>)[name]).toEqual(fixture.response.body);
    });
  }
});

describe('versionRows', () => {
  it('lists the dashboard, each visible agent and the CLI', () => {
    const rows = versionRows(valid);
    expect(rows.map((r) => [r.component, r.installed, r.available, r.minimumSafe, r.state])).toEqual([
      ['Dashboard', 'v4.0.0', 'v4.0.1', 'v4.0.0', 'update'],
      ['Agent edge-01', 'v4.0.1', 'v4.0.1', 'v4.0.0', 'current'],
      ['Agent edge-02', 'v3.9.0', 'v4.0.1', 'v4.0.0', 'unsafe'],
      ['CLI', null, 'v4.0.1', 'v4.0.0', 'unknown'],
    ]);
    expect(rows.at(-1)?.installedNote).toContain('--version');
  });

  it('keeps unknown values unknown, never false or empty', () => {
    const rows = versionRows(missingValues);
    expect(rows.map((r) => [r.installed, r.available, r.minimumSafe, r.state])).toEqual([
      ['dev', null, null, 'unknown'],
      [null, null, null, 'unknown'],
      [null, null, null, 'unknown'],
    ]);
    expect(rows[1].installedNote).toBe('Not reported yet');
  });
});

describe('safetyWarnings', () => {
  it('names each component below its minimum safe release and the reason', () => {
    expect(safetyWarnings(valid)).toEqual([
      'Agent edge-02 runs v3.9.0, older than v4.0.0, the oldest agent release without a known security problem. Upgrade it.',
    ]);
    const dashboardBelow = { ...valid, belowMinimumSafe: { dashboard: true } };
    expect(safetyWarnings(dashboardBelow)[0]).toBe(
      'This dashboard runs v4.0.0, older than v4.0.0, the oldest dashboard release without a known security problem. Upgrade it.',
    );
  });

  it('says nothing when nothing is known', () => {
    expect(safetyWarnings(missingValues)).toEqual([]);
    expect(safetyWarnings(checksOff)).toEqual([]);
  });
});

describe('checkNotice', () => {
  it('is quiet after a fresh good check', () => {
    expect(checkNotice(valid, NOW)).toBeNull();
  });

  it('says when checks are off', () => {
    expect(checkNotice(checksOff, NOW)).toMatchObject({ type: 'info', title: 'Update checks are turned off' });
  });

  it('keeps the last good result after malformed metadata, with its age', () => {
    const notice = checkNotice(staleAfterFailure, Date.parse('2026-12-31T08:00:00.000Z'));
    expect(notice?.type).toBe('warning');
    expect(notice?.body).toBe(
      'The latest release’s metadata was not valid, so it was not used. Showing the last good check, from 25 hours ago.',
    );
  });

  it('says when GitHub could not be reached and nothing was ever read', () => {
    const notice = checkNotice(missingValues, NOW);
    expect(notice?.type).toBe('danger');
    expect(notice?.body).toContain('No release information has been read yet.');
  });

  it('gives the wait for GitHub’s rate limit', () => {
    const limited = { ...valid, failure: 'rate_limited' as const, retryAt: '2026-12-30T06:45:00.000Z' };
    expect(checkNotice(limited, NOW)?.body).toBe(
      'GitHub’s rate limit was reached. Showing the last good check, from 4 minutes ago. Checks resume in 40 min.',
    );
  });
});

describe('cooldown', () => {
  it('counts down to retryAt and never below zero', () => {
    expect(cooldownLeft(valid.retryAt, NOW)).toBe(10 * 60_000);
    expect(cooldownLeft(valid.retryAt, Date.parse('2026-12-30T07:00:00.000Z'))).toBe(0);
    expect(cooldownLeft(null, NOW)).toBe(0);
    expect(cooldownLeft('not a time', NOW)).toBe(0);
  });

  it('rounds the wait up', () => {
    expect(waitText(10 * 60_000)).toBe('10 min');
    expect(waitText(61_000)).toBe('2 min');
    expect(waitText(400)).toBe('1 s');
  });

  it('writes ages in words', () => {
    expect(age('2026-12-30T06:04:30.000Z', NOW)).toBe('less than a minute');
    expect(age('2026-12-30T06:04:00.000Z', NOW)).toBe('1 minute');
    expect(age('2026-12-27T06:05:00.000Z', NOW)).toBe('3 days');
  });
});

describe('releaseLink', () => {
  it('links only to this project’s page for the tag', () => {
    expect(releaseLink(valid.latest)).toBe('https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/v4.0.1');
    expect(releaseLink(null)).toBeNull();
    const latest = valid.latest!;
    expect(releaseLink({ ...latest, url: 'https://example.test/releases/tag/v4.0.1' })).toBeNull();
    expect(releaseLink({ ...latest, url: 'https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/v4.0.2' })).toBeNull();
    expect(releaseLink({ ...latest, version: 'v4.0.1"><script>', url: 'https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/v4.0.1"><script>' })).toBeNull();
  });
});

describe('upgradeCommands', () => {
  it('offers the Compose tag, the digests and both Helm forms as text', () => {
    const commands = upgradeCommands(valid.latest);
    expect(commands.map((c) => c.id)).toEqual(['compose-tag', 'digests', 'helm-tag', 'helm-digest']);
    expect(commands[0].text).toBe('TLD_IMAGE_TAG=v4.0.1');
    expect(commands[1].text).toBe(
      `docker.io/hhftechnology/traefik-log-dashboard@sha256:${'c'.repeat(64)}\ndocker.io/hhftechnology/traefik-log-dashboard-agent@sha256:${'b'.repeat(64)}`,
    );
    expect(commands[2].text).toBe(
      'helm upgrade tld charts/traefik-log-dashboard --reuse-values \\\n  --set dashboard.image.tag=v4.0.1 \\\n  --set agent.image.tag=v4.0.1',
    );
    expect(commands[3].text).toContain(`--set agent.image.digest=sha256:${'b'.repeat(64)}`);
  });

  it('offers nothing without a release or for an odd tag, and no digest form for an odd digest', () => {
    expect(upgradeCommands(null)).toEqual([]);
    const latest = valid.latest!;
    expect(upgradeCommands({ ...latest, version: 'v4.0.1; rm -rf /' })).toEqual([]);
    const odd = { ...latest, images: { ...latest.images, agent: { ...latest.images.agent, digest: 'sha256:$(id)' } } };
    expect(upgradeCommands(odd).map((c) => c.id)).toEqual(['compose-tag', 'helm-tag']);
  });
});
