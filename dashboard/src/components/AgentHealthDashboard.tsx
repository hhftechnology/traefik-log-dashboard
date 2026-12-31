// Agent health: the dashboard's readiness (does it have its store, how many
// agents answer) and, per agent, the last liveness check with what failed and
// what to check. Unreachable, unauthorized and unresolved host (#230) read
// differently. The auto-refresh choice (#209) is the store's; this screen
// only shows and changes it.
import { Activity, RefreshCw } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Card } from '@/yads/components/Card';
import { Checkbox } from '@/yads/components/Checkbox';
import { Table, type TableColumn } from '@/yads/components/Table';
import { errorText } from '@/api/client';
import { agentHost, describeHealth, type HealthTone } from '@/utils/agent-health';
import type { AgentLoadState } from '@/utils/stores/agent-store';
import type { Agent, ApiAgentHealth, ApiHealthReady } from '@/utils/types/agent';
import { formatWhen } from './account/format';
import { useTimeFormat } from '@/hooks/useTimeFormat';

export interface AgentHealthDashboardProps {
  agents: Agent[];
  health: Record<string, ApiAgentHealth>;
  checking: Record<string, boolean>;
  readiness: ApiHealthReady | null;
  state: AgentLoadState;
  error: unknown;
  autoRefresh: boolean;
  lastRefreshAt: number | null;
  onAutoRefreshChange: (on: boolean) => void;
  onRefresh: () => void;
  onCheckNow: (agentId: string) => void;
}

const BADGE: Record<HealthTone, 'green' | 'red' | 'amber' | 'neutral'> = {
  success: 'green',
  danger: 'red',
  warning: 'amber',
  neutral: 'neutral',
};

function Readiness({ readiness }: { readiness: ApiHealthReady | null }) {
  if (!readiness) return null;
  const { configured, reachable } = readiness.agents;
  const agentsLine =
    configured === 0
      ? 'No agents are configured.'
      : reachable === null
        ? `${configured} configured; not all checked yet.`
        : `${reachable} of ${configured} reachable.`;
  return (
    <Card padding={4}>
      <div className="flex flex-wrap items-center gap-x-6 gap-y-2" aria-label="Dashboard readiness">
        <span className="flex items-center gap-2 font-semibold text-content-emphasized">
          <Icon icon={Activity} /> Dashboard
        </span>
        <span>
          Readiness:{' '}
          <Badge color={readiness.status === 'ok' ? 'green' : 'red'}>{readiness.status === 'ok' ? 'Ready' : 'Not ready'}</Badge>
        </span>
        <span className="text-content-subtle">Agents: {agentsLine}</span>
      </div>
    </Card>
  );
}

export default function AgentHealthDashboard({
  agents,
  health,
  checking,
  readiness,
  state,
  error,
  autoRefresh,
  lastRefreshAt,
  onAutoRefreshChange,
  onRefresh,
  onCheckNow,
}: AgentHealthDashboardProps) {
  const { formatTime } = useTimeFormat();
  if (state === 'denied') {
    return <Banner type="warning" title="You don’t have permission to see agents." />;
  }

  const columns: TableColumn<Agent>[] = [
    {
      key: 'name',
      header: 'Agent',
      renderCell: (a) => (
        <span className="flex flex-col">
          <span className="font-semibold text-content-emphasized">{a.name}</span>
          <span className="text-sm text-content-subtle">{agentHost(a.url)}</span>
        </span>
      ),
    },
    {
      key: 'health',
      header: 'Liveness',
      renderCell: (a) => {
        const d = describeHealth(a, health[a.id]);
        return <Badge color={BADGE[d.tone]}>{d.label}</Badge>;
      },
    },
    {
      key: 'details',
      header: 'Details',
      renderCell: (a) => describeHealth(a, health[a.id]).message ?? '—',
    },
    { key: 'lastCheckedAt', header: 'Last checked', renderCell: (a) => formatWhen(health[a.id]?.checkedAt ?? a.lastCheckedAt) },
    {
      key: 'latency',
      header: 'Latency',
      align: 'right',
      renderCell: (a) => {
        const ms = health[a.id]?.latencyMs;
        return ms === null || ms === undefined ? '—' : `${ms} ms`;
      },
    },
    { key: 'version', header: 'Version', renderCell: (a) => health[a.id]?.version ?? '—' },
    {
      key: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      renderCell: (a) => (
        <Button
          appearance="ghost"
          size="small"
          startIcon={RefreshCw}
          disabled={checking[a.id] || a.enabled === false}
          onClick={() => onCheckNow(a.id)}
          aria-label={`Check ${a.name} now`}
        >
          {checking[a.id] ? 'Checking…' : 'Check now'}
        </Button>
      ),
    },
  ];

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Checkbox
          name="agentAutoRefresh"
          label="Refresh every 5 minutes"
          description={lastRefreshAt ? `Last refreshed ${formatTime(lastRefreshAt)}.` : undefined}
          checked={autoRefresh}
          onCheckedChange={(checked: boolean) => onAutoRefreshChange(checked)}
        />
        <Button appearance="secondary" startIcon={RefreshCw} onClick={onRefresh} disabled={state === 'loading'}>
          Refresh now
        </Button>
      </div>
      <Readiness readiness={readiness} />
      {state === 'error' ? (
        <Banner type="danger" title="Couldn’t load agent health" action={<Button size="small" onClick={onRefresh}>Try again</Button>}>
          {errorText(error)}
        </Banner>
      ) : (
        <Table
          label="Agent health"
          columns={columns}
          data={agents}
          idKey="id"
          emptyState={state === 'loading' || state === 'idle' ? 'Loading agent health…' : 'No agents to check yet.'}
        />
      )}
    </div>
  );
}
