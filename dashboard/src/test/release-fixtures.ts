// Release status answers for the component tests, copied from the T23.2
// contract fixtures in api/fixtures/getReleaseStatus and
// api/fixtures/refreshReleaseStatus (the browser tests cannot reach files
// outside the package). src/utils/release-info.test.ts fails when a copy here
// drifts from its fixture.
import type { Schemas } from '@/api/client';
import type { ReleaseStatus } from '@/api/releases';

/** api/fixtures/getReleaseStatus/valid.json */
export const valid: ReleaseStatus = {
  disabled: false,
  checking: false,
  installed: {
    dashboard: 'v4.0.0',
    agents: [
      {
        agentId: 'agt_01',
        name: 'edge-01',
        version: 'v4.0.1',
        apiVersion: '1.0.0',
        updateAvailable: false,
        belowMinimumSafe: false
      },
      {
        agentId: 'agt_02',
        name: 'edge-02',
        version: 'v3.9.0',
        apiVersion: null,
        updateAvailable: true,
        belowMinimumSafe: true
      }
    ]
  },
  latest: {
    version: 'v4.0.1',
    apiVersion: '1.0.0',
    publishedAt: '2026-12-01T10:00:00.000Z',
    url: 'https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/v4.0.1',
    minimumSafe: {
      dashboard: 'v4.0.0',
      agent: 'v4.0.0',
      cli: 'v4.0.0'
    },
    traefikTested: 'v3.8.2',
    images: {
      dashboard: {
        digest: 'sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc',
        repositories: [
          'docker.io/hhftechnology/traefik-log-dashboard',
          'ghcr.io/hhftechnology/traefik-log-dashboard'
        ]
      },
      agent: {
        digest: 'sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',
        repositories: [
          'docker.io/hhftechnology/traefik-log-dashboard-agent',
          'ghcr.io/hhftechnology/traefik-log-dashboard-agent'
        ]
      }
    },
    compatibility: 'Synthetic fixture. Agents and CLIs of 4.x; Traefik 3.x JSON or common access logs.'
  },
  upstreamTraefik: 'v3.9.0',
  belowMinimumSafe: {
    dashboard: false
  },
  updateAvailable: true,
  lastAttempt: '2026-12-30T06:00:00.000Z',
  lastSuccess: '2026-12-30T06:00:01.000Z',
  failure: null,
  retryAt: '2026-12-30T06:15:00.000Z',
  stale: false
};

/** api/fixtures/getReleaseStatus/stale-after-failure.json */
export const staleAfterFailure: ReleaseStatus = {
  disabled: false,
  checking: false,
  installed: {
    dashboard: 'v4.0.0',
    agents: [
      {
        agentId: 'agt_01',
        name: 'edge-01',
        version: 'v4.0.1',
        apiVersion: '1.0.0',
        updateAvailable: false,
        belowMinimumSafe: false
      },
      {
        agentId: 'agt_02',
        name: 'edge-02',
        version: 'v3.9.0',
        apiVersion: null,
        updateAvailable: true,
        belowMinimumSafe: true
      }
    ]
  },
  latest: {
    version: 'v4.0.1',
    apiVersion: '1.0.0',
    publishedAt: '2026-12-01T10:00:00.000Z',
    url: 'https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/v4.0.1',
    minimumSafe: {
      dashboard: 'v4.0.0',
      agent: 'v4.0.0',
      cli: 'v4.0.0'
    },
    traefikTested: 'v3.8.2',
    images: {
      dashboard: {
        digest: 'sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc',
        repositories: [
          'docker.io/hhftechnology/traefik-log-dashboard',
          'ghcr.io/hhftechnology/traefik-log-dashboard'
        ]
      },
      agent: {
        digest: 'sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',
        repositories: [
          'docker.io/hhftechnology/traefik-log-dashboard-agent',
          'ghcr.io/hhftechnology/traefik-log-dashboard-agent'
        ]
      }
    },
    compatibility: 'Synthetic fixture. Agents and CLIs of 4.x; Traefik 3.x JSON or common access logs.'
  },
  upstreamTraefik: 'v3.9.0',
  belowMinimumSafe: {
    dashboard: false
  },
  updateAvailable: true,
  lastAttempt: '2026-12-31T08:00:00.000Z',
  lastSuccess: '2026-12-30T06:00:01.000Z',
  failure: 'invalid_metadata',
  retryAt: null,
  stale: true
};

/** api/fixtures/getReleaseStatus/checks-off.json */
export const checksOff: ReleaseStatus = {
  disabled: true,
  checking: false,
  installed: {
    dashboard: 'v4.0.0',
    agents: []
  },
  latest: null,
  upstreamTraefik: null,
  belowMinimumSafe: {
    dashboard: null
  },
  updateAvailable: null,
  lastAttempt: null,
  lastSuccess: null,
  failure: null,
  retryAt: null,
  stale: true
};

/** api/fixtures/getReleaseStatus/missing-values.json */
export const missingValues: ReleaseStatus = {
  disabled: false,
  checking: false,
  installed: {
    dashboard: 'dev',
    agents: [
      {
        agentId: 'agt_01',
        name: 'edge-01',
        version: null,
        apiVersion: null,
        updateAvailable: null,
        belowMinimumSafe: null
      }
    ]
  },
  latest: null,
  upstreamTraefik: null,
  belowMinimumSafe: {
    dashboard: null
  },
  updateAvailable: null,
  lastAttempt: '2026-12-30T06:00:00.000Z',
  lastSuccess: null,
  failure: 'unavailable',
  retryAt: null,
  stale: true
};

/** api/fixtures/refreshReleaseStatus/cooldown.json (status 429) */
export const refreshCooldown: Schemas['Error'] = {
  error: 'rate_limited',
  message: 'Updates were checked moments ago; try again later.',
  requestId: 'req-fixture-0001',
  details: {
    retryAt: '2026-12-30T06:15:00.000Z'
  }
};

/** api/fixtures/refreshReleaseStatus/checks-off.json (status 409) */
export const refreshChecksOff: Schemas['Error'] = {
  error: 'update_checks_off',
  message: 'Update checks are turned off on this server.',
  requestId: 'req-fixture-0001'
};

/** The answer the component tests treat as now: 06:05, five minutes into the cooldown of valid. */
export const NOW = Date.parse('2026-12-30T06:05:00.000Z');

/** The fixtures this file copies, by export name, for the drift test. */
export const COPIED_FIXTURES = {
  valid: 'getReleaseStatus/valid',
  staleAfterFailure: 'getReleaseStatus/stale-after-failure',
  checksOff: 'getReleaseStatus/checks-off',
  missingValues: 'getReleaseStatus/missing-values',
  refreshCooldown: 'refreshReleaseStatus/cooldown',
  refreshChecksOff: 'refreshReleaseStatus/checks-off',
} as const;
