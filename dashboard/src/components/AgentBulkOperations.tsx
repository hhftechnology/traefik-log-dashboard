// Bulk actions on agents: pick agents, then enable, disable or delete them in
// one bulkAgents call. Agents defined by environment variables can't be
// picked, and say why. A delete asks first and names every agent it removes.
import { useState } from 'react';
import { Lock, Power, PowerOff, Trash2 } from 'lucide-react';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Checkbox } from '@/yads/components/Checkbox';
import { Table, type TableColumn } from '@/yads/components/Table';
import { errorText } from '@/api/client';
import type { AgentLoadState } from '@/utils/stores/agent-store';
import { isEnvironmentAgent, type Agent, type ApiAgentBulkResult } from '@/utils/types/agent';
import { ConfirmDialog } from './account/ConfirmDialog';

export type BulkAction = 'enable' | 'disable' | 'delete';

export interface AgentBulkOperationsProps {
  agents: Agent[];
  state: AgentLoadState;
  canWrite: boolean;
  envOnly: boolean;
  onBulk: (action: BulkAction, agentIds: string[]) => Promise<ApiAgentBulkResult>;
}

const DONE: Record<BulkAction, string> = { enable: 'Enabled', disable: 'Disabled', delete: 'Deleted' };

function plural(count: number): string {
  return `${count} ${count === 1 ? 'agent' : 'agents'}`;
}

export default function AgentBulkOperations({ agents, state, canWrite, envOnly, onBulk }: AgentBulkOperationsProps) {
  const [selected, setSelected] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [outcome, setOutcome] = useState<{ type: 'success' | 'warning' | 'danger'; title: string; lines: string[] } | null>(null);

  if (state === 'denied') {
    return <Banner type="warning" title="You don’t have permission to see agents." />;
  }

  const changeable = agents.filter((a) => !isEnvironmentAgent(a));
  const locked = !canWrite || envOnly;
  const picked = agents.filter((a) => selected.includes(a.id) && !isEnvironmentAgent(a));
  const allPicked = changeable.length > 0 && picked.length === changeable.length;

  const toggle = (id: string, on: boolean) =>
    setSelected((current) => (on ? [...new Set([...current, id])] : current.filter((x) => x !== id)));

  const run = async (action: BulkAction) => {
    if (picked.length === 0) return;
    const names = new Map(picked.map((a) => [a.id, a.name]));
    setBusy(true);
    setOutcome(null);
    try {
      const result = await onBulk(action, picked.map((a) => a.id));
      const failed = result.items.filter((item) => !item.ok);
      const ok = result.items.length - failed.length;
      setSelected([]);
      setOutcome({
        type: failed.length === 0 ? 'success' : ok === 0 ? 'danger' : 'warning',
        title: failed.length === 0 ? `${DONE[action]} ${plural(ok)}.` : `${DONE[action]} ${plural(ok)}; ${failed.length} failed.`,
        lines: failed.map((item) => `${names.get(item.agentId) ?? item.agentId}: ${item.error ?? 'failed'}`),
      });
    } catch (error) {
      setOutcome({ type: 'danger', title: 'The change was not made.', lines: [errorText(error)] });
    } finally {
      setBusy(false);
    }
  };

  const columns: TableColumn<Agent>[] = [
    {
      key: 'select',
      header: (
        <Checkbox
          name="selectAllAgents"
          label={<span className="sr-only">Select every agent that can change</span>}
          checked={allPicked}
          indeterminate={picked.length > 0 && !allPicked}
          disabled={locked || changeable.length === 0}
          onCheckedChange={(on: boolean) => setSelected(on ? changeable.map((a) => a.id) : [])}
        />
      ),
      renderCell: (a) => (
        <Checkbox
          name="selectAgent"
          label={<span className="sr-only">{`Select ${a.name}`}</span>}
          checked={selected.includes(a.id) && !isEnvironmentAgent(a)}
          disabled={locked || isEnvironmentAgent(a)}
          onCheckedChange={(on: boolean) => toggle(a.id, on)}
        />
      ),
    },
    { key: 'name', header: 'Agent', renderCell: (a) => <span className="font-medium text-content-emphasized">{a.name}</span> },
    { key: 'enabled', header: 'State', renderCell: (a) => (a.enabled === false ? 'Disabled' : 'Enabled') },
    {
      key: 'source',
      header: 'Notes',
      renderCell: (a) =>
        isEnvironmentAgent(a) ? (
          <Badge color="neutral" startIcon={Lock}>
            Managed by environment
          </Badge>
        ) : (
          '—'
        ),
    },
  ];

  return (
    <div className="flex flex-col gap-4">
      {envOnly && (
        <Banner type="info" title="Agents are managed by environment variables.">
          Bulk changes are off. Change the agents in the dashboard’s environment and restart it.
        </Banner>
      )}
      {!canWrite && !envOnly && <Banner type="info" title="You can see agents but not change them." />}
      {outcome && (
        <Banner type={outcome.type} title={outcome.title} onDismiss={() => setOutcome(null)} dismissLabel="Dismiss result">
          {outcome.lines.length > 0 && (
            <ul className="list-inside list-disc">
              {outcome.lines.map((line) => (
                <li key={line}>{line}</li>
              ))}
            </ul>
          )}
        </Banner>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-sm text-content-subtle" aria-live="polite">
          {picked.length === 0 ? 'No agents selected.' : `${plural(picked.length)} selected.`}
        </span>
        <Button
          appearance="secondary"
          size="small"
          startIcon={Power}
          disabled={locked || busy || picked.length === 0}
          onClick={() => run('enable')}
        >
          Enable
        </Button>
        <Button
          appearance="secondary"
          size="small"
          startIcon={PowerOff}
          disabled={locked || busy || picked.length === 0}
          onClick={() => run('disable')}
        >
          Disable
        </Button>
        <ConfirmDialog
          trigger={
            <Button appearance="destructive" size="small" startIcon={Trash2} disabled={locked || busy || picked.length === 0}>
              Delete
            </Button>
          }
          title={`Delete ${plural(picked.length)}?`}
          description={
            <>
              <span className="block">These agents are removed from the dashboard. This can’t be undone:</span>
              <span className="mt-2 block" aria-label="Agents to delete">
                {picked.map((a) => a.name).join(', ')}
              </span>
            </>
          }
          confirmLabel={`Delete ${plural(picked.length)}`}
          onConfirm={() => run('delete')}
        />
      </div>
      <Table
        label="Agents for bulk actions"
        columns={columns}
        data={agents}
        idKey="id"
        emptyState={state === 'loading' || state === 'idle' ? 'Loading agents…' : 'No agents yet.'}
      />
    </div>
  );
}
