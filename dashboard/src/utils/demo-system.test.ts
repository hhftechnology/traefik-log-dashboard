import { describe, expect, it } from 'vitest';
import { demoSystemStats } from './demo-system';

describe('demoSystemStats', () => {
  it('answers as an agent with monitoring on, with every value known', () => {
    const state = demoSystemStats(new Date('2026-01-02T03:04:05.678Z'));
    expect(state.error).toBeNull();
    expect(state.loading).toBe(false);
    expect(state.data?.agentId).toBe(state.agentId);
    expect(state.data?.monitoring).toBe('enabled');
    expect(state.data?.collectedAt).toBe('2026-01-02T03:04:05.678Z');
    expect(state.data?.cpu.usagePercent).not.toBeNull();
    for (const part of [state.data!.memory, ...state.data!.disks]) {
      expect(part.usedBytes!).toBeLessThan(part.totalBytes!);
    }
  });
});
