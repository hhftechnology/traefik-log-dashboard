// Whether the selected agent answered the dashboard's last question about its
// host. The live stream can't tell: it runs between the browser and the
// dashboard, and stays open while the agent behind it is stopped.
import { ApiError } from '@/api/client';

let unreachable: string | null = null;
const listeners = new Set<() => void>();

/** Whether an error says that the dashboard could not reach the agent. */
export function isAgentUnreachable(error: ApiError): boolean {
  if (error.code === 'agent_unreachable') return true;
  // Another agent_ code is an answer: a wrong token, an old version.
  return (error.status === 502 || error.status === 504) && !error.code.startsWith('agent_');
}

export const agentReachStore = {
  report(agentId: string, reached: boolean): void {
    const next = reached ? null : agentId;
    if (next === unreachable) return;
    unreachable = next;
    listeners.forEach((listener) => listener());
  },
  /** The agent that could not be reached last time, or null. */
  getUnreachable: () => unreachable,
  subscribe(listener: () => void): () => void {
    listeners.add(listener);
    return () => void listeners.delete(listener);
  },
};
