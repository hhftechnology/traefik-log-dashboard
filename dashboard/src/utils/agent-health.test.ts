// #230: each failed check reads as its own state, and the message names the
// host and the setting to check.
import { describe, expect, it } from 'vitest';
import { agentHost, describeHealth } from './agent-health';
import type { ApiAgentHealth } from './types/agent';

const agent = { url: 'http://traefik-agent:5000', enabled: true, health: 'unknown' as const };

function check(over: Partial<ApiAgentHealth>): ApiAgentHealth {
  return {
    agentId: 'agent-001',
    status: 'offline',
    checkedAt: '2026-01-02T03:04:05.678Z',
    latencyMs: null,
    version: null,
    error: null,
    message: null,
    ...over,
  };
}

describe('describeHealth', () => {
  it('names the host and the setting for an unresolved host (#230)', () => {
    const d = describeHealth(agent, check({ error: 'agent_unresolvable' }));
    expect(d.kind).toBe('unresolved');
    expect(d.label).toBe('Unresolved host');
    expect(d.message).toContain('“traefik-agent”');
    expect(d.message).toContain('agent URL');
  });

  it('tells unreachable, unauthorized and unresolved apart', () => {
    const kinds = [
      describeHealth(agent, check({ error: 'agent_unreachable' })).kind,
      describeHealth(agent, check({ status: 'unauthorized', error: 'agent_unauthorized' })).kind,
      describeHealth(agent, check({ error: 'agent_unresolvable' })).kind,
      describeHealth(agent, check({ error: 'agent_timeout' })).kind,
      describeHealth(agent, check({ error: 'agent_incompatible' })).kind,
    ];
    expect(new Set(kinds).size).toBe(5);
    expect(kinds[0]).toBe('unreachable');
    expect(kinds[1]).toBe('unauthorized');
  });

  it('reads the list status before any check was fetched', () => {
    expect(describeHealth({ ...agent, health: 'online' }).label).toBe('Online');
    expect(describeHealth({ ...agent, health: 'offline' }).kind).toBe('unreachable');
    expect(describeHealth({ ...agent, health: 'unauthorized' }).kind).toBe('unauthorized');
    expect(describeHealth(agent).label).toBe('Not checked yet');
  });

  it('says a disabled agent is not checked, whatever its last status', () => {
    expect(describeHealth({ ...agent, enabled: false }, check({ status: 'online' })).kind).toBe('disabled');
  });

  it('never repeats a token or the server message in its text', () => {
    const d = describeHealth(agent, check({ error: 'agent_unauthorized', message: 'synthetic-secret-value' }));
    expect(d.message).not.toContain('synthetic-secret-value');
  });
});

describe('agentHost', () => {
  it('returns the host name, or the text when it is not a URL', () => {
    expect(agentHost('https://agent-01.example.test:5000/base')).toBe('agent-01.example.test');
    expect(agentHost('not a url')).toBe('not a url');
  });
});
