// useSummaries reads the server's summaries for an agent and range. A new
// agent or range aborts the read in flight and clears the old answer, so
// nothing stale is shown under the new label (#187).
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { useState } from 'react';
import { summaryData } from '@/test/summary-fixtures';
import {
  DEFAULT_RANGE,
  resolveRange,
  useSummaries,
  type SummaryData,
  type SummaryFetcher,
  type SummaryQuery,
  type SummaryRange,
} from './useSummaries';

interface Pending {
  query: SummaryQuery;
  signal: AbortSignal;
  resolve: (data: SummaryData) => void;
  reject: (error: unknown) => void;
}

function controlledFetcher() {
  const calls: Pending[] = [];
  const fetcher: SummaryFetcher = (query, signal) =>
    new Promise<SummaryData>((resolve, reject) => {
      calls.push({ query, signal, resolve, reject });
    });
  return { calls, fetcher };
}

let setRangeOutside: (range: SummaryRange) => void = () => {};

function Probe({ fetcher, agentId }: { fetcher: SummaryFetcher; agentId?: string }) {
  const [range, setRange] = useState<SummaryRange>(DEFAULT_RANGE);
  setRangeOutside = setRange;
  const { data, loading, error, reload } = useSummaries({ agentId, range, fetcher, refreshMs: 0 });
  return (
    <div>
      <p data-testid="state">{loading ? 'loading' : error ? 'error' : data ? `total ${data.overview.requests.total}` : 'empty'}</p>
      <button onClick={reload}>Reload</button>
    </div>
  );
}

describe('resolveRange', () => {
  it('turns a preset into the hour before now and keeps a custom range', () => {
    const now = new Date('2026-01-02T01:00:00.000Z');
    expect(resolveRange(DEFAULT_RANGE, now)).toEqual({ from: '2026-01-02T00:00:00.000Z', to: '2026-01-02T01:00:00.000Z' });
    expect(resolveRange({ kind: 'preset', preset: '7d' }, now).from).toBe('2025-12-26T01:00:00.000Z');
    const custom = { kind: 'custom' as const, from: '2026-01-01T00:00:00.000Z', to: '2026-01-01T06:00:00.000Z' };
    expect(resolveRange(custom, now)).toEqual({ from: custom.from, to: custom.to });
  });
});

describe('useSummaries', () => {
  it('asks for the agent, the range and the top entries, then shows the answer', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} agentId="agt_synthetic_1" />);
    await expect.element(screen.getByTestId('state')).toHaveTextContent('loading');
    expect(calls).toHaveLength(1);
    expect(calls[0].query.agentIds).toEqual(['agt_synthetic_1']);
    expect(calls[0].query.top).toBe(100);
    expect(Date.parse(calls[0].query.to) - Date.parse(calls[0].query.from)).toBe(60 * 60_000);

    calls[0].resolve(summaryData());
    await expect.element(screen.getByTestId('state')).toHaveTextContent('total 11560');
    await screen.unmount();
  });

  it('leaves the agent out so the server picks the ones the session may read', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} />);
    expect(calls[0].query.agentIds).toBeUndefined();
    await screen.unmount();
  });

  it('aborts the old read on a range change and never shows its answer', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} />);
    calls[0].resolve(summaryData({ services: 17 }));
    await expect.element(screen.getByTestId('state')).toHaveTextContent('total 11560');

    setRangeOutside({ kind: 'preset', preset: '24h' });
    await expect.element(screen.getByTestId('state')).toHaveTextContent('loading');
    expect(calls).toHaveLength(2);
    setRangeOutside({ kind: 'preset', preset: '7d' });
    await vi.waitFor(() => expect(calls).toHaveLength(3));
    expect(calls[1].signal.aborted).toBe(true);

    // The aborted 24-hour read answers late; it must not show.
    calls[1].resolve(summaryData({ services: 2 }));
    calls[2].resolve(summaryData({ services: 1 }));
    await expect.element(screen.getByTestId('state')).toHaveTextContent('total 1000');
    await screen.unmount();
  });

  it('reports an error and reads again on reload', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} />);
    calls[0].reject(new Error('boom'));
    await expect.element(screen.getByTestId('state')).toHaveTextContent('error');
    await screen.getByRole('button', { name: 'Reload' }).click();
    await vi.waitFor(() => expect(calls).toHaveLength(2));
    calls[1].resolve(summaryData());
    await expect.element(screen.getByTestId('state')).toHaveTextContent('total 11560');
    await screen.unmount();
  });

  it('aborts the read in flight on unmount', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} />);
    await screen.unmount();
    expect(calls[0].signal.aborted).toBe(true);
  });
});
