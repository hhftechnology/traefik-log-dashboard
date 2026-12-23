// Plain-language health for one agent, from the server's last check
// (getAgentHealth / checkAgentHealth) or, before one was read, from the
// agent's status in the list.
//
// The states the screens tell apart: online, unreachable, unauthorized,
// unresolved host (#230), timed out, needs an upgrade, disabled and not
// checked yet. Messages name the host and the setting to check, never a token.
import type { Agent, ApiAgentHealth } from './types/agent';

export type HealthKind =
  | 'online'
  | 'unreachable'
  | 'unauthorized'
  | 'unresolved'
  | 'timeout'
  | 'incompatible'
  | 'disabled'
  | 'unknown';

export type HealthTone = 'success' | 'danger' | 'warning' | 'neutral';

export interface HealthDescription {
  kind: HealthKind;
  label: string;
  tone: HealthTone;
  /** What failed and what to check; null when there is nothing to fix. */
  message: string | null;
}

/** The host part of an agent URL, or the URL itself when it does not parse. */
export function agentHost(url: string): string {
  try {
    return new URL(url).hostname || url;
  } catch {
    return url;
  }
}

function kindOf(agent: Pick<Agent, 'enabled' | 'health'>, health: ApiAgentHealth | null | undefined): HealthKind {
  if (agent.enabled === false) return 'disabled';
  const error = health?.error ?? null;
  const status = health?.status ?? agent.health ?? 'unknown';
  if (status === 'online' && !error) return 'online';
  switch (error) {
    case 'agent_unresolvable':
      return 'unresolved';
    case 'agent_unauthorized':
      return 'unauthorized';
    case 'agent_timeout':
      return 'timeout';
    case 'agent_incompatible':
      return 'incompatible';
    default:
      break;
  }
  if (status === 'online') return 'online';
  if (status === 'unauthorized') return 'unauthorized';
  if (status === 'offline') return 'unreachable';
  return 'unknown';
}

export function describeHealth(
  agent: Pick<Agent, 'url' | 'enabled' | 'health'>,
  health?: ApiAgentHealth | null,
): HealthDescription {
  const host = agentHost(agent.url);
  const kind = kindOf(agent, health);
  switch (kind) {
    case 'online':
      return { kind, label: 'Online', tone: 'success', message: null };
    case 'unresolved':
      return {
        kind,
        label: 'Unresolved host',
        tone: 'danger',
        message: `The host “${host}” does not resolve. Check the agent URL in this agent’s settings, and the agent’s service or container name.`,
      };
    case 'unauthorized':
      return {
        kind,
        label: 'Unauthorized',
        tone: 'danger',
        message: `The agent at “${host}” refused the token. Replace the token in this agent’s settings with the agent’s TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN.`,
      };
    case 'timeout':
      return {
        kind,
        label: 'Timed out',
        tone: 'warning',
        message: `The agent at “${host}” did not answer in time. Check that it is running and that the port in the agent URL is right.`,
      };
    case 'incompatible':
      return {
        kind,
        label: 'Needs upgrade',
        tone: 'warning',
        message: `The agent at “${host}” has no v4 health check. Upgrade the agent to v4.`,
      };
    case 'unreachable':
      return {
        kind,
        label: 'Unreachable',
        tone: 'danger',
        message: `The dashboard could not reach the agent at “${host}”. Check that it is running and that the agent URL and port are right.`,
      };
    case 'disabled':
      return { kind, label: 'Disabled', tone: 'neutral', message: 'Not checked while disabled.' };
    default:
      return { kind: 'unknown', label: 'Not checked yet', tone: 'neutral', message: null };
  }
}
