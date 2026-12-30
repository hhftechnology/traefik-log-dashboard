// useGeography reads the country summary for an agent and range. A new agent
// or range aborts the read in flight and clears the old rows, so nothing
// stale is shown under the new label, and nothing it does looks an address up.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { useState } from 'react';
import { countriesAnswer } from '@/test/geography-fixtures';
import { DEFAULT_RANGE, type SummaryRange } from './useSummaries';
import { useGeography } from './useGeography';
import type { GeographyCountries, GeographyFetcher, GeographyQuery } from '@/utils/geography';

interface Pending {
  query: GeographyQuery;
  signal: AbortSignal;
  resolve: (data: GeographyCountries) => void;
  reject: (error: unknown) => void;
}

function controlledFetcher() {
  const calls: Pending[] = [];
  const fetcher: GeographyFetcher = (query, signal) =>
    new Promise<GeographyCountries>((resolve, reject) => {
      calls.push({ query, signal, resolve, reject });
    });
  return { calls, fetcher };
}

let setRangeOutside: (range: SummaryRange) => void = () => {};
let setAgentOutside: (agent: string) => void = () => {};

function Probe({ fetcher, enabled = true }: { fetcher: GeographyFetcher; enabled?: boolean }) {
  const [range, setRange] = useState<SummaryRange>(DEFAULT_RANGE);
  const [agentId, setAgent] = useState('a1');
  setRangeOutside = setRange;
  setAgentOutside = setAgent;
  const { data, loading, error } = useGeography({ agentId, range, fetcher, refreshMs: 0, enabled });
  const text = loading
    ? 'loading'
    : error
      ? 'error'
      : data
        ? `total ${data.total} private ${data.private} unknown ${data.unknown} countries ${data.countries.map((c) => `${c.code}=${c.requests}`).join(',')}${data.incomplete ? ' incomplete' : ''}`
        : 'empty';
  return <p data-testid="state">{text}</p>;
}

describe('useGeography', () => {
  it('asks for the agent, the range and 100 countries, then returns the counts', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} />);
    await expect.element(screen.getByTestId('state')).toHaveTextContent('loading');
    expect(calls).toHaveLength(1);
    expect(calls[0].query.agentIds).toEqual(['a1']);
    expect(calls[0].query.top).toBe(100);
    expect(Date.parse(calls[0].query.to) - Date.parse(calls[0].query.from)).toBe(60 * 60_000);
    calls[0].resolve(countriesAnswer());
    await expect.element(screen.getByTestId('state')).toHaveTextContent('total 23 private 6 unknown 5 countries DE=6,FR=3,GB=2,US=1');
    await screen.unmount();
  });

  it('aborts the old read on a range change and never shows its rows', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} />);
    setRangeOutside({ kind: 'preset', preset: '24h' });
    await vi.waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[0].signal.aborted).toBe(true);
    calls[0].resolve(countriesAnswer());
    calls[1].resolve(countriesAnswer({ items: [{ countryCode: 'FR', requests: 1 }], totals: { requests: 1, privateRequests: 0, unknownRequests: 0 } }));
    await expect.element(screen.getByTestId('state')).toHaveTextContent('total 1 private 0 unknown 0 countries FR=1');
    await screen.unmount();
  });

  it('aborts the old read on an agent change and clears the old rows', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} />);
    calls[0].resolve(countriesAnswer());
    await expect.element(screen.getByTestId('state')).toMatchTextContent(/^total 23/);
    setAgentOutside('a2');
    await vi.waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1].query.agentIds).toEqual(['a2']);
    await expect.element(screen.getByTestId('state')).toHaveTextContent('loading');
    await screen.unmount();
  });

  it('marks an incomplete range', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} />);
    calls[0].resolve(countriesAnswer({ interval: { from: '2026-01-02T10:00:00.000Z', to: '2026-01-02T10:05:00.000Z', complete: false, granularity: 'minute' } }));
    await expect.element(screen.getByTestId('state')).toMatchTextContent(/incomplete$/);
    await screen.unmount();
  });

  it('reads nothing when turned off', async () => {
    const { calls, fetcher } = controlledFetcher();
    const screen = await render(<Probe fetcher={fetcher} enabled={false} />);
    await expect.element(screen.getByTestId('state')).toHaveTextContent('empty');
    expect(calls).toHaveLength(0);
    await screen.unmount();
  });
});
