// Answers every API call a page makes from the shared contract fixtures in
// api/fixtures, so browser tests never reach a real server or the network.
//
//   const api = await mockApi(page);
//   await page.goto('settings/agents');
//   expect(api.unmatched).toEqual([]);   // when a test needs every call known
//
// Each operation's valid.json answers its method and path. A call with no
// fixture gets the contract's error body (components.schemas.Error) with
// status 404, and is recorded in `unmatched`. Requests to any other host are
// aborted, so a stray font, map tile or analytics call cannot leave the
// machine. Tests can add or replace answers with `overrides`.
import { readFileSync, readdirSync } from 'node:fs';
import path from 'node:path';
import type { Page, Request, Route } from '@playwright/test';
import type { components } from '../../../src/api/schema';

type ApiError = components['schemas']['Error'];

export interface MockAnswer {
  status: number;
  body?: unknown;
}

export interface MockOverride extends Partial<MockAnswer> {
  method: string;
  /** Path without the base path or query, for example /api/v1/agents. */
  path: string;
  /** Answers each call afresh, for state that changes during a test. */
  respond?: (request: Request) => MockAnswer;
}

export interface ApiMock {
  /** Every API call answered, as "METHOD /path". */
  calls: string[];
  /** API calls that had no fixture and got the not_found error body. */
  unmatched: string[];
}

interface Fixture {
  request: { method: string; path: string };
  response: MockAnswer;
}

const fixturesDir = path.resolve(__dirname, '..', '..', '..', '..', 'api', 'fixtures');

function key(method: string, pathname: string): string {
  return `${method.toUpperCase()} ${pathname}`;
}

function loadFixtures(): Map<string, MockAnswer> {
  const answers = new Map<string, MockAnswer>();
  for (const entry of readdirSync(fixturesDir, { withFileTypes: true })) {
    if (!entry.isDirectory()) continue;
    let text: string;
    try {
      text = readFileSync(path.join(fixturesDir, entry.name, 'valid.json'), 'utf8');
    } catch {
      continue; // stream/ and other folders without a plain call
    }
    const fixture = JSON.parse(text) as Fixture;
    answers.set(key(fixture.request.method, fixture.request.path), fixture.response);
  }
  return answers;
}

const fixtures = loadFixtures();

export function notFoundBody(method: string, pathname: string): ApiError {
  return {
    error: 'not_found',
    message: `No synthetic fixture for ${method} ${pathname}.`,
    requestId: 'synthetic-request-0001',
  };
}

/**
 * Strips the app's base path so /tld/api/v1/x and /api/v1/x find the same
 * fixture. Returns null for a path outside the API.
 */
function apiPath(pathname: string): string | null {
  const at = pathname.indexOf('/api/');
  return at === -1 ? null : pathname.slice(at);
}

/** A page, or a browser context to answer every tab of it alike. */
export type MockTarget = Pick<Page, 'route'>;

export async function mockApi(page: MockTarget, overrides: MockOverride[] = []): Promise<ApiMock> {
  const answers = new Map<string, MockAnswer | ((request: Request) => MockAnswer)>(fixtures);
  for (const o of overrides) {
    answers.set(key(o.method, o.path), o.respond ?? { status: o.status ?? 200, body: o.body });
  }
  const mock: ApiMock = { calls: [], unmatched: [] };

  await page.route('**/*', async (route: Route) => {
    const request = route.request();
    const url = new URL(request.url());
    const local = url.hostname === '127.0.0.1' || url.hostname === 'localhost';
    if (!local) {
      await route.abort('blockedbyclient');
      return;
    }
    const pathname = apiPath(url.pathname);
    if (pathname === null) {
      await route.fallback();
      return;
    }
    const k = key(request.method(), pathname);
    mock.calls.push(k);
    const stored = answers.get(k);
    const answer = typeof stored === 'function' ? stored(request) : stored;
    if (answer) {
      await route.fulfill({
        status: answer.status,
        contentType: 'application/json',
        body: answer.body === undefined ? '' : JSON.stringify(answer.body),
      });
      return;
    }
    mock.unmatched.push(k);
    await route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify(notFoundBody(request.method(), pathname)),
    });
  });

  return mock;
}
