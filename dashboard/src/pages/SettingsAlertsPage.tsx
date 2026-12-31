// Alert settings on the v1 API: rules, notification destinations and the
// history of what was sent. The server evaluates rules and delivers every
// notification whether or not this page is open; the page only reads and
// changes settings, asks for a test, and shows the outcome.
//
// What each role sees (permissions from the contract, enforced by the server):
//   viewer    alerts:read             rules and history, read-only
//   operator  + alerts:write          adds and changes rules on the agents it
//             + notifications:read    can see (a rule over every agent needs
//                                     access to every agent); sees destinations
//   admin     + notifications:write   also manages destinations
// Controls the user lacks are hidden or disabled with the reason; a 403 from
// the server is still shown, and an optimistic change is put back.
import { useState, useSyncExternalStore } from 'react';
import { Bell, Lock, Pencil, Play, Plus, Send, TestTube, Trash2 } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Card } from '@/yads/components/Card';
import { Table, type TableColumn } from '@/yads/components/Table';
import { Tabs } from '@/yads/components/Tabs';
import { ApiError, errorText } from '@/api/client';
import AlertRuleFormModal from '@/components/AlertRuleFormModal';
import WebhookFormModal from '@/components/WebhookFormModal';
import { ConfirmDialog } from '@/components/account/ConfirmDialog';
import DeliveryHistory from '@/components/alerts/DeliveryHistory';
import RuleTestDialog from '@/components/alerts/RuleTestDialog';
import { DashboardShell } from '@/components/layout/DashboardShell';
import { useMountEffect } from '@/hooks/useMountEffect';
import { useSession } from '@/hooks/useSession';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { DESTINATION_TYPE_LABELS, INTERVALS, STATE_LABELS, TRIGGER_LABELS, summarizeState } from '@/utils/alert-rules';
import { useAgents } from '@/utils/contexts/AgentContext';
import { createAlertStore } from '@/utils/stores/alert-store';
import { createNotificationStore } from '@/utils/stores/notification-store';
import { createWebhookStore } from '@/utils/stores/webhook-store';
import { toast } from '@/utils/toast';
import type { AlertRule, AlertRuleTestResult, Destination, DestinationCreate, DestinationUpdate } from '@/utils/types/alerting';

type Tab = 'rules' | 'destinations' | 'history';

const NO_PERMISSION = 'You don’t have permission for this.';

function refusal(error: unknown, denied: string): string {
  if (error instanceof ApiError && error.status === 403) return denied;
  return errorText(error);
}

function useStore<S>(store: { subscribe: (l: () => void) => () => void; getSnapshot: () => S }): S {
  return useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);
}

function triggerDetail(rule: AlertRule): string {
  if (rule.triggerType === 'interval') return `every ${INTERVALS.find((i) => i.value === rule.interval)?.label ?? rule.interval}`;
  if (rule.triggerType === 'daily_summary') return `daily at ${rule.scheduleTimeUtc ?? '09:00'} UTC`;
  return `${rule.windowMinutes}-minute window`;
}

export default function SettingsAlertsPage() {
  const { can, user } = useSession();
  const { agents } = useAgents();
  const { formatDateTime } = useTimeFormat();
  const [stores] = useState(() => ({
    rules: createAlertStore(),
    destinations: createWebhookStore(),
    history: createNotificationStore(),
  }));
  const rules = useStore(stores.rules);
  const destinations = useStore(stores.destinations);

  const canRead = can('alerts:read');
  const canWriteRules = can('alerts:write');
  const canReadDestinations = can('notifications:read');
  const canWriteDestinations = can('notifications:write');
  const seesEveryAgent = user !== null && (user.role === 'admin' || user.agentAccess.all);

  const [tab, setTab] = useState<Tab>('rules');
  const [ruleForm, setRuleForm] = useState<{ open: boolean; rule: AlertRule | null }>({ open: false, rule: null });
  const [destinationForm, setDestinationForm] = useState<{ open: boolean; destination: Destination | null }>({
    open: false,
    destination: null,
  });
  const [ruleTest, setRuleTest] = useState<{ open: boolean; name: string; result: AlertRuleTestResult | null; error: unknown }>({
    open: false,
    name: '',
    result: null,
    error: null,
  });
  const [running, setRunning] = useState(false);
  const [testingDestination, setTestingDestination] = useState<string | null>(null);

  useMountEffect(() => {
    if (!canRead) return;
    void stores.rules.load();
    if (canReadDestinations) void stores.destinations.load();
  });

  const agentOptions = agents.map((a) => ({ id: a.id, name: a.name }));
  const agentName = (id: string) => agents.find((a) => a.id === id)?.name ?? id;
  const destinationName = (id: string) => destinations.items.find((d) => d.id === id)?.name ?? null;

  /** Whether the user may change this rule: its agent, or every agent for a rule over all. */
  const canEditRule = (rule: AlertRule) => canWriteRules && (rule.agentId === null ? seesEveryAgent : true);

  if (!canRead || rules.state === 'denied') {
    return (
      <DashboardShell title="Alert configuration">
        <div className="mx-auto w-full max-w-6xl">
          <Banner type="warning" title="You don’t have permission to see alerts.">
            Ask an administrator for the alerts:read permission.
          </Banner>
        </div>
      </DashboardShell>
    );
  }

  const toggleRule = async (rule: AlertRule) => {
    try {
      await stores.rules.setEnabled(rule.id, !rule.enabled);
      toast.success(rule.enabled ? `“${rule.name}” is off` : `“${rule.name}” is on`);
    } catch (error) {
      toast.error(`Couldn’t change “${rule.name}”`, { description: refusal(error, NO_PERMISSION) });
    }
  };

  const removeRule = async (rule: AlertRule) => {
    try {
      await stores.rules.remove(rule.id);
      toast.success(`“${rule.name}” is deleted`);
    } catch (error) {
      toast.error(`Couldn’t delete “${rule.name}”`, { description: refusal(error, NO_PERMISSION) });
    }
  };

  const testRule = async (rule: AlertRule) => {
    setRuleTest({ open: true, name: rule.name, result: null, error: null });
    try {
      const result = await stores.rules.test(rule.id);
      setRuleTest((t) => ({ ...t, result }));
    } catch (error) {
      setRuleTest((t) => ({ ...t, error }));
    }
  };

  const runNow = async () => {
    setRunning(true);
    try {
      await stores.rules.run();
      toast.success('The server is evaluating the enabled rules now', {
        description: 'Windows already evaluated are not evaluated again, so nothing is sent twice.',
      });
    } catch (error) {
      if (error instanceof ApiError && error.code === 'alert_run_in_progress') {
        toast.error('A run is already in progress', { description: 'Try again when it ends.' });
      } else {
        toast.error('Couldn’t start a run', { description: refusal(error, NO_PERMISSION) });
      }
    } finally {
      setRunning(false);
    }
  };

  const toggleDestination = async (d: Destination) => {
    try {
      await stores.destinations.setEnabled(d.id, !d.enabled);
      toast.success(d.enabled ? `“${d.name}” is off` : `“${d.name}” is on`);
    } catch (error) {
      toast.error(`Couldn’t change “${d.name}”`, { description: refusal(error, NO_PERMISSION) });
    }
  };

  const removeDestination = async (d: Destination) => {
    try {
      await stores.destinations.remove(d.id);
      toast.success(`“${d.name}” is deleted`);
      // The server removed it from the rules that named it.
      void stores.rules.load();
    } catch (error) {
      toast.error(`Couldn’t delete “${d.name}”`, { description: refusal(error, NO_PERMISSION) });
    }
  };

  const testDestination = async (d: Destination) => {
    setTestingDestination(d.id);
    try {
      const result = await stores.destinations.test(d.id);
      if (result.ok) toast.success(`“${d.name}” accepted the test message`);
      else toast.error(`The test message to “${d.name}” was not delivered`, { description: result.message ?? undefined });
    } catch (error) {
      toast.error(`Couldn’t test “${d.name}”`, { description: refusal(error, NO_PERMISSION) });
    } finally {
      setTestingDestination(null);
    }
  };

  const saveDestination = async (body: DestinationCreate | DestinationUpdate) => {
    const editing = destinationForm.destination;
    if (editing) await stores.destinations.update(editing.id, body as DestinationUpdate);
    else await stores.destinations.create(body as DestinationCreate);
  };

  const ruleColumns: TableColumn<AlertRule>[] = [
    {
      key: 'name',
      header: 'Rule',
      renderCell: (r) => (
        <span className="flex flex-col gap-1">
          <span className="flex flex-wrap items-center gap-2">
            <span className="font-semibold text-content-emphasized">{r.name}</span>
            <Badge color="blue">{TRIGGER_LABELS[r.triggerType]}</Badge>
            {!r.enabled && <Badge color="neutral">Off</Badge>}
          </span>
          <span className="text-sm text-content-subtle">{triggerDetail(r)}</span>
          {r.description && <span className="text-sm text-content-subtle">{r.description}</span>}
        </span>
      ),
    },
    { key: 'agent', header: 'Watches', renderCell: (r) => (r.agentId === null ? 'Every agent' : agentName(r.agentId)) },
    {
      key: 'destinations',
      header: 'Sends to',
      renderCell: (r) => {
        const names = r.destinationIds.map(destinationName).filter((n): n is string => n !== null);
        if (!canReadDestinations || names.length === 0) {
          return r.destinationIds.length === 1 ? '1 destination' : `${r.destinationIds.length} destinations`;
        }
        const others = r.destinationIds.length - names.length;
        return `${names.join(', ')}${others > 0 ? ` and ${others} more` : ''}`;
      },
    },
    {
      key: 'state',
      header: 'State',
      renderCell: (r) => {
        const s = summarizeState(r.state);
        return (
          <span className="flex flex-col gap-1">
            {s ? (
              <span>
                <Badge color={STATE_LABELS[s.status].tone}>
                  {STATE_LABELS[s.status].label}
                  {s.of > 1 ? ` on ${s.count} of ${s.of} agents` : ''}
                </Badge>
              </span>
            ) : (
              <span className="text-sm text-content-subtle">Not evaluated yet</span>
            )}
            <span className="text-sm text-content-subtle">
              Last alert: {r.lastTriggeredAt ? formatDateTime(r.lastTriggeredAt, { noSeconds: true }) : 'never'}
            </span>
          </span>
        );
      },
    },
    {
      key: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      renderCell: (r) => {
        if (!canWriteRules) return null;
        if (!canEditRule(r)) {
          return (
            <span className="flex items-center justify-end gap-1 text-sm text-content-subtle">
              <Icon icon={Lock} size="small" /> Needs access to every agent
            </span>
          );
        }
        return (
          <span className="flex flex-wrap items-center justify-end gap-2">
            <Button appearance="ghost" size="small" startIcon={TestTube} aria-label={`Test ${r.name}`} onClick={() => void testRule(r)}>
              Test
            </Button>
            <Button
              appearance="ghost"
              size="small"
              aria-label={`${r.enabled ? 'Turn off' : 'Turn on'} ${r.name}`}
              onClick={() => void toggleRule(r)}
            >
              {r.enabled ? 'Turn off' : 'Turn on'}
            </Button>
            <Button
              appearance="ghost"
              size="small"
              startIcon={Pencil}
              aria-label={`Edit ${r.name}`}
              onClick={() => setRuleForm({ open: true, rule: r })}
            >
              Edit
            </Button>
            <ConfirmDialog
              trigger={
                <Button appearance="ghost" size="small" startIcon={Trash2} aria-label={`Delete ${r.name}`}>
                  Delete
                </Button>
              }
              title={`Delete “${r.name}”?`}
              description="The server stops evaluating it. Its history stays until retention removes it. This can’t be undone."
              confirmLabel="Delete rule"
              onConfirm={() => removeRule(r)}
            />
          </span>
        );
      },
    },
  ];

  const destinationColumns: TableColumn<Destination>[] = [
    {
      key: 'name',
      header: 'Destination',
      renderCell: (d) => (
        <span className="flex flex-wrap items-center gap-2">
          <span className="font-semibold text-content-emphasized">{d.name}</span>
          {!d.enabled && <Badge color="neutral">Off</Badge>}
        </span>
      ),
    },
    { key: 'type', header: 'Type', renderCell: (d) => DESTINATION_TYPE_LABELS[d.type] ?? d.type },
    {
      key: 'target',
      header: 'Sends to',
      renderCell: (d) =>
        d.secretSet ? (
          <span className="flex flex-col gap-0.5">
            <code className="text-sm break-all">{d.target ?? 'Stored'}</code>
            {d.chatId && <span className="text-sm text-content-subtle">Chat {d.chatId}</span>}
          </span>
        ) : (
          <Badge color="amber">{d.type === 'telegram' ? 'No bot token stored' : 'No URL stored'}</Badge>
        ),
    },
    {
      key: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      renderCell: (d) =>
        canWriteDestinations ? (
          <span className="flex flex-wrap items-center justify-end gap-2">
            <Button
              appearance="ghost"
              size="small"
              startIcon={Send}
              aria-label={`Send a test to ${d.name}`}
              disabled={testingDestination === d.id || !d.secretSet}
              onClick={() => void testDestination(d)}
            >
              {testingDestination === d.id ? 'Sending…' : 'Test'}
            </Button>
            <Button
              appearance="ghost"
              size="small"
              aria-label={`${d.enabled ? 'Turn off' : 'Turn on'} ${d.name}`}
              onClick={() => void toggleDestination(d)}
            >
              {d.enabled ? 'Turn off' : 'Turn on'}
            </Button>
            <Button
              appearance="ghost"
              size="small"
              startIcon={Pencil}
              aria-label={`Edit ${d.name}`}
              onClick={() => setDestinationForm({ open: true, destination: d })}
            >
              Edit
            </Button>
            <ConfirmDialog
              trigger={
                <Button appearance="ghost" size="small" startIcon={Trash2} aria-label={`Delete ${d.name}`}>
                  Delete
                </Button>
              }
              title={`Delete “${d.name}”?`}
              description="It is removed from every rule that sends to it, and its waiting deliveries are cancelled. This can’t be undone."
              confirmLabel="Delete destination"
              onConfirm={() => removeDestination(d)}
            />
          </span>
        ) : null,
    },
  ];

  const rulesLoading = rules.state === 'idle' || rules.state === 'loading';
  const destinationsLoading = destinations.state === 'idle' || destinations.state === 'loading';

  return (
    <DashboardShell title="Alert configuration">
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-4">
        <p className="text-content-subtle">The server checks these rules and sends the notifications, whether or not this page is open.</p>
        {!canWriteRules && (
          <Banner type="info" title="You can view alert rules.">
            Adding or changing them needs the alerts:write permission.
          </Banner>
        )}

        <Tabs value={tab} onValueChange={(value) => setTab(value as Tab)}>
          <Tabs.List aria-label="Alert settings" className="overflow-x-auto">
            <Tabs.Tab value="rules">Rules ({rules.items.length})</Tabs.Tab>
            {canReadDestinations && <Tabs.Tab value="destinations">Destinations ({destinations.items.length})</Tabs.Tab>}
            <Tabs.Tab value="history">History</Tabs.Tab>
          </Tabs.List>

          <Tabs.Panel value="rules">
            <div className="flex flex-col gap-4 pt-4">
              {canWriteRules && (
                <div className="flex flex-wrap gap-2">
                  <Button appearance="primary" startIcon={Plus} onClick={() => setRuleForm({ open: true, rule: null })}>
                    Add a rule
                  </Button>
                  <Button
                    appearance="secondary"
                    startIcon={Play}
                    onClick={() => void runNow()}
                    disabled={running || rules.items.length === 0}
                  >
                    {running ? 'Starting…' : 'Evaluate now'}
                  </Button>
                </div>
              )}
              {rules.state === 'ready' && rules.error !== null && (
                <Banner type="warning" title="Couldn’t refresh the rules">
                  {errorText(rules.error)}
                </Banner>
              )}
              {rules.state === 'error' ? (
                <Banner
                  type="danger"
                  title="Couldn’t load the alert rules"
                  action={
                    <Button size="small" onClick={() => void stores.rules.load()}>
                      Try again
                    </Button>
                  }
                >
                  {errorText(rules.error)}
                </Banner>
              ) : rules.state === 'ready' && rules.items.length === 0 ? (
                <Card padding={4}>
                  <div className="flex flex-col items-center gap-3 text-center">
                    <Icon icon={Bell} size="x-large" className="text-content-subtle" />
                    <h2 className="text-lg font-semibold text-content-emphasized">No alert rules yet</h2>
                    <p className="max-w-prose text-content-subtle">
                      A rule watches an agent’s traffic and sends a notification when a threshold is crossed, or a report on a
                      schedule.
                    </p>
                    {canWriteRules && (
                      <Button appearance="primary" startIcon={Plus} onClick={() => setRuleForm({ open: true, rule: null })}>
                        Add a rule
                      </Button>
                    )}
                  </div>
                </Card>
              ) : (
                <Table
                  label="Alert rules"
                  columns={ruleColumns}
                  data={rules.items}
                  idKey="id"
                  verticalAlign="top"
                  emptyState={rulesLoading ? 'Loading alert rules…' : 'No alert rules.'}
                />
              )}
            </div>
          </Tabs.Panel>

          {canReadDestinations && (
            <Tabs.Panel value="destinations">
              <div className="flex flex-col gap-4 pt-4">
                {canWriteDestinations ? (
                  <div>
                    <Button appearance="primary" startIcon={Plus} onClick={() => setDestinationForm({ open: true, destination: null })}>
                      Add a destination
                    </Button>
                  </div>
                ) : (
                  <Banner type="info" title="You can view destinations.">
                    Adding, changing or testing them needs the notifications:write permission.
                  </Banner>
                )}
                {destinations.state === 'denied' ? (
                  <Banner type="warning" title="You don’t have permission to see destinations." />
                ) : destinations.state === 'error' ? (
                  <Banner
                    type="danger"
                    title="Couldn’t load the destinations"
                    action={
                      <Button size="small" onClick={() => void stores.destinations.load()}>
                        Try again
                      </Button>
                    }
                  >
                    {errorText(destinations.error)}
                  </Banner>
                ) : (
                  <Table
                    label="Notification destinations"
                    columns={destinationColumns}
                    data={destinations.items}
                    idKey="id"
                    verticalAlign="top"
                    emptyState={destinationsLoading ? 'Loading destinations…' : 'No destinations yet. Add one to start receiving alerts.'}
                  />
                )}
              </div>
            </Tabs.Panel>
          )}

          <Tabs.Panel value="history">
            <div className="pt-4">
              <DeliveryHistory store={stores.history} rules={rules.items} agents={agentOptions} />
            </div>
          </Tabs.Panel>
        </Tabs>
      </div>

      <AlertRuleFormModal
        open={ruleForm.open}
        onOpenChange={(open) => setRuleForm((f) => ({ open, rule: open ? f.rule : null }))}
        rule={ruleForm.rule}
        agents={agentOptions}
        canWatchEveryAgent={seesEveryAgent}
        destinations={canReadDestinations && destinations.state === 'ready' ? destinations.items : null}
        onSubmit={async (body) => {
          if (ruleForm.rule) await stores.rules.update(ruleForm.rule.id, body);
          else await stores.rules.create(body);
        }}
      />
      <WebhookFormModal
        open={destinationForm.open}
        onOpenChange={(open) => setDestinationForm((f) => ({ open, destination: open ? f.destination : null }))}
        destination={destinationForm.destination}
        onSubmit={saveDestination}
        onTest={(id) => stores.destinations.test(id)}
        onTestDraft={(body) => stores.destinations.testDraft(body)}
      />
      <RuleTestDialog
        open={ruleTest.open}
        onOpenChange={(open) => setRuleTest((t) => ({ ...t, open }))}
        ruleName={ruleTest.name}
        result={ruleTest.result}
        error={ruleTest.error}
        agents={agentOptions}
      />
    </DashboardShell>
  );
}
