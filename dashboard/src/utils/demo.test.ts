import { describe, expect, it } from 'vitest';
import { generateDemoLogs, generateTimeSeriesLogs } from './demo';

// RFC 5737 documentation ranges: never a real network or person.
const DOCUMENTATION_RANGE = /^(192\.0\.2|198\.51\.100|203\.0\.113)\.([1-9]\d?|1\d\d|2[0-4]\d|25[0-4])$/;

describe('demo data', () => {
  it('uses only documentation-range client addresses', () => {
    const logs = [...generateDemoLogs(500), ...generateTimeSeriesLogs(10, 20)];
    expect(logs.length).toBeGreaterThan(0);
    for (const log of logs) {
      expect(log.ClientHost).toMatch(DOCUMENTATION_RANGE);
      expect(log.ClientAddr.startsWith(`${log.ClientHost}:`)).toBe(true);
    }
  });
});
