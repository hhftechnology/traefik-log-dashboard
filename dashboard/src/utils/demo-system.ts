// Made-up host resources for the public demo page, which has no agent to ask.
// They have the contract's shape, so the system section draws them as it
// would a real agent's answer.
import type { SystemStatsState } from '@/hooks/useSystemStats';

const DEMO_AGENT_ID = 'demo-agent';
const GIB = 1024 ** 3;

export function demoSystemStats(now = new Date()): SystemStatsState {
  return {
    agentId: DEMO_AGENT_ID,
    data: {
      agentId: DEMO_AGENT_ID,
      monitoring: 'enabled',
      collectedAt: now.toISOString(),
      cpu: { usagePercent: 23.5, cores: 4 },
      memory: { totalBytes: 8 * GIB, usedBytes: 4.6 * GIB },
      disks: [{ path: '/', totalBytes: 100 * GIB, usedBytes: 41 * GIB }],
    },
    error: null,
    loading: false,
  };
}
