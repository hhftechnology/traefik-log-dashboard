// Picks the agent the dashboard reads from (header). Built on YADS Select.
//
// Replaces the legacy shadcn agent selector, which was unreadable in dark mode
// (#167): its trigger and options now take YADS surface and content tokens. An
// agent's status is spelled out in the option text as well as shown by the
// location icon, so it is never carried by color alone.
import { useState } from 'react';
import { MapPin, Server } from 'lucide-react';
import { Select } from '@/yads/components/Select';
import { Text } from '@/yads/components/Text';
import { useAgents } from '@/utils/contexts/AgentContext';
import { useMountEffect } from '@/hooks/useMountEffect';
import type { Agent } from '@/utils/types/agent';

const STATUS_LABEL: Record<NonNullable<Agent['status']> | 'unknown', string> = {
  online: 'Online',
  offline: 'Offline',
  checking: 'Checking',
  unknown: 'Status unknown',
};

export function agentStatusLabel(agent: Agent, checking = false): string {
  return STATUS_LABEL[checking ? 'checking' : (agent.status ?? 'unknown')];
}

function describe(agent: Agent, checking: boolean): string {
  const parts = [agentStatusLabel(agent, checking), agent.location];
  if (agent.tags && agent.tags.length > 0) parts.push(agent.tags.slice(0, 2).join(', '));
  if (agent.description) parts.push(agent.description);
  return parts.join(' · ');
}

export interface AgentPickerProps {
  agents: Agent[];
  selectedId: string | null;
  onSelect: (agentId: string) => void;
  checking?: Record<string, boolean>;
  className?: string;
}

/** The selector itself, without the agent store, so it can be tested alone. */
export function AgentPicker({ agents, selectedId, onSelect, checking = {}, className }: AgentPickerProps) {
  if (agents.length === 0) {
    return (
      <Text render={<span />} size="sm" color="subtle" className={className}>
        No agents configured
      </Text>
    );
  }

  return (
    <Select
      aria-label="Agent"
      placeholder="Select an agent"
      value={selectedId}
      onValueChange={(value) => {
        if (typeof value === 'string') onSelect(value);
      }}
      className={className ?? 'w-70'}
    >
      <Select.Group label={`Available agents (${agents.length})`}>
        {agents.map((agent) => (
          <Select.Item
            key={agent.id}
            value={agent.id}
            startIcon={agent.location === 'on-site' ? Server : MapPin}
            description={
              // A long description ends in dots; the settings page has all of it.
              <span className="line-clamp-2 break-words" title={describe(agent, Boolean(checking[agent.id]))}>
                {describe(agent, Boolean(checking[agent.id]))}
              </span>
            }
            className="max-w-[min(28rem,calc(100vw-3rem))]"
          >
            {`Agent #${agent.number} · ${agent.name}`}
          </Select.Item>
        ))}
      </Select.Group>
    </Select>
  );
}

/** Checks one agent's status once when it becomes the selected agent. */
// Not aborted on unmount: an aborted check would leave the agent marked
// "checking" in the store, and the check is a single short request.
function CheckOnSelect({ agentId, onCheck }: { agentId: string; onCheck: (agentId: string) => void }) {
  useMountEffect(() => {
    void onCheck(agentId);
  });
  return null;
}

export default function AgentSelector({ className }: { className?: string }) {
  const { agents, selectedAgent, selectAgent, checkAgentStatus } = useAgents();
  const [checking, setChecking] = useState<Record<string, boolean>>({});

  const check = async (agentId: string) => {
    setChecking((previous) => ({ ...previous, [agentId]: true }));
    try {
      await checkAgentStatus(agentId);
    } finally {
      setChecking((previous) => ({ ...previous, [agentId]: false }));
    }
  };

  return (
    <>
      {selectedAgent && <CheckOnSelect key={selectedAgent.id} agentId={selectedAgent.id} onCheck={check} />}
      <AgentPicker
        agents={agents}
        selectedId={selectedAgent?.id ?? null}
        onSelect={selectAgent}
        checking={checking}
        className={className}
      />
    </>
  );
}
