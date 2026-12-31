// Agent settings: the agents the user may see, their health, bulk actions,
// and import and export, all on the v1 API.
//
// Agents defined by environment variables are listed but locked: their edit
// and delete controls are disabled with the reason beside them. The server
// enforces the same (agent_env_managed), and a refusal is shown, not hidden.
import { useState } from 'react';
import { Lock, Pencil, Plus, Server, Trash2 } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Card } from '@/yads/components/Card';
import { Table, pixel, proportional, type TableColumn } from '@/yads/components/Table';
import { Tabs } from '@/yads/components/Tabs';
import { errorText } from '@/api/client';
import AgentBulkOperations from '@/components/AgentBulkOperations';
import AgentFormModal from '@/components/AgentFormModal';
import AgentHealthDashboard from '@/components/AgentHealthDashboard';
import AgentImportExport from '@/components/AgentImportExport';
import { ConfirmDialog } from '@/components/account/ConfirmDialog';
import { DashboardShell } from '@/components/layout/DashboardShell';
import { useAgentHealth } from '@/hooks/useAgentHealth';
import { useSession } from '@/hooks/useSession';
import { describeHealth, type HealthTone } from '@/utils/agent-health';
import { useAgents } from '@/utils/contexts/AgentContext';
import type { AgentFormValues } from '@/utils/stores/agent-store';
import { isEnvironmentAgent, type Agent } from '@/utils/types/agent';

type Tab = 'agents' | 'health' | 'bulk' | 'transfer';

const BADGE: Record<HealthTone, 'green' | 'red' | 'amber' | 'neutral'> = {
  success: 'green',
  danger: 'red',
  warning: 'amber',
  neutral: 'neutral',
};

const ENV_REASON = 'Managed by environment';

function HealthTab() {
  const { agents, snapshot } = useAgents();
  const h = useAgentHealth();
  return (
    <AgentHealthDashboard
      agents={agents}
      health={h.health}
      checking={h.checking}
      readiness={h.readiness}
      state={snapshot.state}
      error={snapshot.error}
      autoRefresh={h.autoRefresh}
      lastRefreshAt={h.lastRefreshAt}
      onAutoRefreshChange={h.setAutoRefresh}
      onRefresh={() => void h.refresh()}
      onCheckNow={(id) => void h.checkNow(id)}
    />
  );
}

function EmptyAgents({ canAdd, envOnly, onAdd }: { canAdd: boolean; envOnly: boolean; onAdd: () => void }) {
  return (
    <Card padding={4}>
      <div className="flex flex-col items-center gap-3 text-center">
        <Icon icon={Server} size="x-large" className="text-content-subtle" />
        <h2 className="text-lg font-semibold text-content-emphasized">Connect your first agent</h2>
        <p className="max-w-prose text-content-subtle">
          {envOnly
            ? 'Agents are managed by environment variables, and none are set. Add AGENT_1_URL and AGENT_1_TOKEN to the dashboard’s environment and restart it.'
            : 'An agent runs next to Traefik and reads its logs. Add one here with its URL and token.'}
        </p>
        {canAdd && (
          <Button appearance="primary" startIcon={Plus} onClick={onAdd}>
            Add an agent
          </Button>
        )}
      </div>
    </Card>
  );
}

export default function SettingsAgentsPage() {
  const { can } = useSession();
  const { agents, selectedAgent, snapshot, store } = useAgents();
  const [tab, setTab] = useState<Tab>('agents');
  const [formOpen, setFormOpen] = useState(false);
  const [editing, setEditing] = useState<Agent | null>(null);

  const canRead = can('agents:read');
  const canWrite = can('agents:write');
  const envOnly = snapshot.envOnly;
  const canAdd = canWrite && !envOnly;
  const envCount = agents.filter(isEnvironmentAgent).length;

  const openForm = (agent: Agent | null) => {
    setEditing(agent);
    setFormOpen(true);
  };

  const submit = async (values: AgentFormValues) => {
    if (editing) await store.update(editing.id, values);
    else await store.create(values);
  };

  const remove = async (agent: Agent) => {
    try {
      await store.remove(agent.id);
    } catch {
      // The store already put the agent back and said why.
    }
  };

  if (!canRead || snapshot.state === 'denied') {
    return (
      <DashboardShell title="Agent management">
        <div className="mx-auto w-full max-w-6xl">
          <Banner type="warning" title="You don’t have permission to see agents.">
            Ask an administrator for the agents:read permission.
          </Banner>
        </div>
      </DashboardShell>
    );
  }

  const columns: TableColumn<Agent>[] = [
    {
      key: 'name',
      header: 'Agent',
      width: proportional(3, 260),
      renderCell: (a) => (
        <span className="flex flex-col gap-1">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="min-w-0 font-semibold wrap-anywhere text-content-emphasized">{a.name}</span>
            {isEnvironmentAgent(a) && (
              <Badge color="neutral" startIcon={Lock}>
                Environment
              </Badge>
            )}
            {selectedAgent?.id === a.id && <Badge color="blue">Selected</Badge>}
          </span>
          {a.description && <span className="text-sm text-content-subtle">{a.description}</span>}
        </span>
      ),
    },
    { key: 'url', header: 'URL', width: proportional(3, 220), renderCell: (a) => <code className="break-all text-sm">{a.url}</code> },
    {
      key: 'status',
      header: 'Status',
      width: pixel(132),
      renderCell: (a) => {
        const d = describeHealth(a);
        return <Badge color={BADGE[d.tone]}>{d.label}</Badge>;
      },
    },
    { key: 'token', header: 'Token', width: pixel(96), renderCell: (a) => (a.tokenSet ? 'Stored' : 'None') },
    {
      key: 'actions',
      header: <span className="sr-only">Actions</span>,
      width: pixel(canWrite ? 340 : 48),
      align: 'right',
      renderCell: (a) => {
        if (!canWrite) return null;
        const locked = isEnvironmentAgent(a);
        const reasonId = `agent-locked-${a.id}`;
        return (
          <span className="flex items-center justify-end gap-2">
            {locked && (
              <span id={reasonId} className="flex items-center whitespace-nowrap gap-1 text-sm text-content-subtle">
                <Icon icon={Lock} size="small" /> {ENV_REASON}
              </span>
            )}
            <Button
              appearance="ghost"
              size="small"
              startIcon={Pencil}
              disabled={locked || envOnly}
              aria-describedby={locked ? reasonId : undefined}
              aria-label={`Edit ${a.name}`}
              onClick={() => openForm(a)}
            >
              Edit
            </Button>
            <ConfirmDialog
              trigger={
                <Button
                  appearance="ghost"
                  size="small"
                  startIcon={Trash2}
                  disabled={locked || envOnly}
                  aria-describedby={locked ? reasonId : undefined}
                  aria-label={`Delete ${a.name}`}
                >
                  Delete
                </Button>
              }
              title={`Delete “${a.name}”?`}
              description="The dashboard stops reading this agent’s logs. Stored records stay until retention removes them. This can’t be undone."
              confirmLabel="Delete agent"
              onConfirm={() => remove(a)}
            />
          </span>
        );
      },
    },
  ];

  const loading = snapshot.state === 'idle' || snapshot.state === 'loading';

  return (
    <DashboardShell title="Agent management">
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-4">
        <p className="text-content-subtle">Agents run next to Traefik and send its logs to this dashboard.</p>
        {envOnly && (
          <Banner type="info" title="Agents are managed by environment variables.">
            Adding, editing and deleting agents is off here. Change the dashboard’s environment and restart it.
          </Banner>
        )}
        {!envOnly && envCount > 0 && (
          <Banner type="info" title={`${envCount === 1 ? 'One agent comes' : `${envCount} agents come`} from environment variables.`}>
            Those are marked Environment and can only be changed in the dashboard’s environment.
          </Banner>
        )}
        {snapshot.state === 'ready' && snapshot.error !== null && (
          <Banner type="warning" title="Couldn’t refresh the agent list">
            {errorText(snapshot.error)}
          </Banner>
        )}

        <Tabs value={tab} onValueChange={(value) => setTab(value as Tab)}>
          <Tabs.List aria-label="Agent settings" className="overflow-x-auto">
            <Tabs.Tab value="agents">Agents ({agents.length})</Tabs.Tab>
            <Tabs.Tab value="health">Health</Tabs.Tab>
            <Tabs.Tab value="bulk">Bulk actions</Tabs.Tab>
            <Tabs.Tab value="transfer">Import and export</Tabs.Tab>
          </Tabs.List>

          <Tabs.Panel value="agents">
            <div className="flex flex-col gap-4 pt-4">
              {canAdd && (
                <div>
                  <Button appearance="primary" startIcon={Plus} onClick={() => openForm(null)}>
                    Add an agent
                  </Button>
                </div>
              )}
              {snapshot.state === 'error' ? (
                <Banner
                  type="danger"
                  title="Couldn’t load the agents"
                  action={
                    <Button size="small" onClick={() => void store.load()}>
                      Try again
                    </Button>
                  }
                >
                  {errorText(snapshot.error)}
                </Banner>
              ) : snapshot.state === 'ready' && agents.length === 0 ? (
                <EmptyAgents canAdd={canAdd} envOnly={envOnly} onAdd={() => openForm(null)} />
              ) : (
                <Table label="Agents" columns={columns} data={agents} idKey="id" emptyState={loading ? 'Loading agents…' : 'No agents.'} />
              )}
            </div>
          </Tabs.Panel>

          <Tabs.Panel value="health">
            <div className="pt-4">
              <HealthTab />
            </div>
          </Tabs.Panel>

          <Tabs.Panel value="bulk">
            <div className="pt-4">
              <AgentBulkOperations
                agents={agents}
                state={snapshot.state}
                canWrite={canWrite}
                envOnly={envOnly}
                onBulk={(action, ids) => store.bulk(action, ids)}
              />
            </div>
          </Tabs.Panel>

          <Tabs.Panel value="transfer">
            <div className="pt-4">
              <AgentImportExport
                agents={agents}
                state={snapshot.state}
                canWrite={canWrite}
                envOnly={envOnly}
                onExport={() => store.exportAgents()}
                onPreview={(parsed) => store.previewImport(parsed)}
                onApply={(request) => store.applyImport(request)}
              />
            </div>
          </Tabs.Panel>
        </Tabs>
      </div>

      <AgentFormModal
        open={formOpen}
        onOpenChange={(open) => {
          setFormOpen(open);
          if (!open) setEditing(null);
        }}
        agent={editing}
        onSubmit={submit}
        onTestConnection={(id) => store.checkNow(id)}
      />
    </DashboardShell>
  );
}
