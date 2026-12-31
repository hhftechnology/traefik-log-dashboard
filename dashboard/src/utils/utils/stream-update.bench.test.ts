// Times the work TabbedDashboard does on every log store notification
// (T18.5): sorting the loaded records newest first and deriving the
// records and recent errors the sections read. Printed, not asserted:
//   TLD_BENCH=1 pnpm exec vitest run --project unit src/utils/utils/stream-update.bench.test.ts
import { describe, expect, it } from 'vitest';
import type { TraefikLog } from '@/utils/types';
import { calculateMetrics, recentErrors } from './metric-calculator';
import { sortLogsByTime } from './log-utils';

const T0 = Date.parse('2026-01-02T03:04:05.678Z');

function logs(n: number): TraefikLog[] {
  return Array.from({ length: n }, (_, i) => ({
    StartUTC: new Date(T0 + ((i * 7919) % n) * 10).toISOString(),
    StartLocal: '',
    ClientHost: `198.51.100.${i % 50}`,
    RequestAddr: 'app.example.com',
    RequestHost: 'app.example.com',
    RequestMethod: 'GET',
    RequestPath: `/items/${i % 997}`,
    RequestUserAgent: 'synthetic-agent/1.0',
    DownstreamStatus: i % 9 === 0 ? 500 : 200,
    Duration: 1_000_000 + i,
    ServiceName: `svc-${i % 4}@docker`,
    RouterName: `r-${i % 4}@docker`,
    ServiceURL: 'http://192.0.2.20:8080',
  }) as unknown as TraefikLog);
}

function time(label: string, fn: () => unknown, rounds = 60) {
  for (let i = 0; i < 5; i += 1) fn();
  const samples: number[] = [];
  for (let i = 0; i < rounds; i += 1) {
    const t = performance.now();
    fn();
    samples.push(performance.now() - t);
  }
  samples.sort((a, b) => a - b);
  const line = `BENCH ${label}: median ${samples[Math.floor(rounds / 2)].toFixed(2)} ms, p95 ${samples[Math.ceil(rounds * 0.95) - 1].toFixed(2)} ms`;
  console.log(line);
  return line;
}

describe.skipIf(process.env.TLD_BENCH !== '1')('per-update work', () => {
  it('prints timings for 1,000 and 5,000 records', () => {
    for (const n of [1000, 5000]) {
      const data = logs(n);
      // Before T18.5 the dashboard ran calculateMetrics on every update.
      time(`${n} records: sortLogsByTime + calculateMetrics`, () => calculateMetrics(sortLogsByTime(data), [], 10));
      time(`${n} records: sortLogsByTime + recentErrors`, () => recentErrors(sortLogsByTime(data)));
      time(`${n} records: sortLogsByTime only`, () => sortLogsByTime(data));
    }
    expect(true).toBe(true);
  });
});
