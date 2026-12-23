// The agent as the web client shows it, built from the v1 API's Agent
// (api/openapi.yaml, components.schemas.Agent) by agent-store.ts.
//
// The browser never holds an agent token: the API returns only `tokenSet`,
// and this type has no place for a token on purpose.
import type { components } from '@/api/schema';

export type ApiAgent = components['schemas']['Agent'];
export type ApiAgentCreate = components['schemas']['AgentCreate'];
export type ApiAgentUpdate = components['schemas']['AgentUpdate'];
export type ApiAgentHealth = components['schemas']['AgentHealth'];
export type ApiAgentExport = components['schemas']['AgentExport'];
export type ApiAgentImportRequest = components['schemas']['AgentImportRequest'];
export type ApiAgentImportResult = components['schemas']['AgentImportResult'];
export type ApiAgentBulkResult = components['schemas']['AgentBulkResult'];
export type ApiHealthReady = components['schemas']['HealthReady'];

/** What the last health check found, as the API reports it. */
export type AgentHealthStatus = ApiAgent['status'];

export interface Agent {
  id: string;
  name: string;
  /** Base URL the dashboard server uses to reach the agent. */
  url: string;
  /**
   * env: defined by environment variables and read-only in the UI.
   * The store always sets the fields below; they are optional only so the
   * header selector's fixtures (T16.4) keep their v3 shape.
   */
  source?: 'env' | 'user';
  enabled?: boolean;
  /** Whether a token is stored on the server. The token itself never is here. */
  tokenSet?: boolean;
  /** The API's status: online, offline, unauthorized or unknown. */
  health?: AgentHealthStatus;
  /** Last health check; null before the first one. */
  lastCheckedAt?: string | null;
  /**
   * The selector's simpler status (online, offline or checking). An
   * unauthorized agent reads as offline here; `health` keeps the difference.
   */
  status?: 'online' | 'offline' | 'checking';
  /** Position in the list, from 1, for the selector's "Agent #n" label. */
  number: number;
  /**
   * v4 has no agent location. Kept for the header selector (T16.4), which
   * still reads it; every agent from the API reads as on-site.
   */
  location: 'on-site' | 'off-site';
  description?: string;
  /** v4 has no tags; kept optional for the header selector. */
  tags?: string[];
}

export function isEnvironmentAgent(agent: Pick<Agent, 'source'>): boolean {
  return agent.source === 'env';
}
