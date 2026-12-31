// The request explorer on its own: it never shows one filter's records under
// another's trail, reads the log only for the current one, and offers only
// values the API can filter by.
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import type { AccessLogFetcher, AccessLogPage } from '@/hooks/useAccessLogs';
import { DEFAULT_RANGE } from '@/hooks/useSummaries';
import type { AccessLogRecord, ExploreFilters } from '@/utils/explore';
import ExplorePanel from './ExplorePanel';

const record = (id: string, over: Partial<AccessLogRecord> = {}): AccessLogRecord => ({
  id, time: '2026-01-02T00:00:00.000Z', clientIp: '192.0.2.1', method: 'GET', host: 'a.example.test', path: `/${id}`, status: 200,
  durationMs: 10, sizeBytes: 100, service: 'a@docker', router: 'a@docker', entryPoint: 'web', countryCode: null, ...over,
});

function Harness({ fetcher, start = {} }: { fetcher: AccessLogFetcher; start?: ExploreFilters }) {
  const [filters, setFilters] = useState<ExploreFilters | null>(start);
  return (
    <ExplorePanel open={filters !== null} agentId="agt_1" filters={filters ?? {}} range={DEFAULT_RANGE} onExplore={setFilters} fetcher={fetcher} />
  );
}

describe('ExplorePanel', () => {
  it('drops a slow answer that belongs to an earlier step', async () => {
    const slow: { answer?: (page: AccessLogPage) => void; signal?: AbortSignal } = {};
    const fetcher: AccessLogFetcher = (query, signal) => {
      if (query.filters.status) return Promise.resolve({ items: [record('new', { status: 404 })], nextCursor: null });
      slow.signal = signal;
      return new Promise((resolve) => (slow.answer = resolve));
    };
    const screen = await render(<Harness fetcher={fetcher} />);
    await expect.element(screen.getByRole('status', { name: 'Loading requests' })).toBeVisible();
    await screen.getByRole('radio', { name: '4xx' }).click();
    await expect.element(screen.getByText('/new')).toBeVisible();
    expect(slow.signal!.aborted).toBe(true);
    slow.answer!({ items: [record('old')], nextCursor: null });
    await expect.element(screen.getByText('/new')).toBeVisible();
    await expect.element(screen.getByText('/old')).not.toBeInTheDocument();
  });

  it('offers no filter for a missing value, and says what it does not know', async () => {
    const items = [record('x', { service: null, status: null, durationMs: null, sizeBytes: null })];
    const screen = await render(<Harness fetcher={async () => ({ items, nextCursor: null })} />);
    await screen.getByRole('button', { name: /\/x/ }).click();
    await expect.element(screen.getByRole('button', { name: 'Only host a.example.test' })).toBeVisible();
    await expect.element(screen.getByRole('button', { name: /Only service/ })).not.toBeInTheDocument();
    await expect.element(screen.getByRole('button', { name: /Only status/ })).not.toBeInTheDocument();
  });

  it('reads once per step, not on every render', async () => {
    const fetcher = vi.fn<AccessLogFetcher>(async () => ({ items: [record('a'), record('b')], nextCursor: null }));
    const screen = await render(<Harness fetcher={fetcher} start={{ service: 'a@docker' }} />);
    await screen.getByRole('button', { name: /200.*\/a/ }).click();
    await expect.element(screen.getByText('192.0.2.1')).toBeVisible();
    expect(fetcher).toHaveBeenCalledTimes(1);
    await screen.getByRole('button', { name: 'Refresh' }).click();
    await expect.poll(() => fetcher.mock.calls.length).toBe(2);
  });
});
