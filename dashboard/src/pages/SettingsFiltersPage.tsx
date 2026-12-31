// Filter settings: which of the records this browser holds the dashboard
// shows. Every change is saved as it is made.
import { useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Pencil, Plus, RefreshCw, Save, Trash2, X } from 'lucide-react';
import { useFilters } from '@/utils/contexts/FilterContext';
import { FilterCondition } from '@/utils/types/filter';
import { describeCondition, parseIPPattern } from '@/utils/utils/filter-utils';
import { addressProblem, headerNameProblem, pathProblem, statusCodeProblem, traefikNameProblem, type Problem } from '@/utils/validate';
import { useSession } from '@/hooks/useSession';
import FilterBuilder from '@/components/filters/FilterBuilder';
import SavedFilterMenu from '@/components/filters/SavedFilterMenu';
import { AccountSection as Section } from '@/components/account/AccountSection';
import { ConfirmDialog } from '@/components/account/ConfirmDialog';
import { DashboardShell } from '@/components/layout/DashboardShell';
import { Badge } from '@/yads/components/Badge';
import { Button } from '@/yads/components/Button';
import { Checkbox } from '@/yads/components/Checkbox';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';

/** What adding a value came to: the value to keep, or why it was refused. */
type Added<T> = { value: T } | { error: string };

// Addresses and ranges are kept in canonical form, so one written two ways is added once.
function parseAddress(raw: string, list: string[]): Added<string> {
  const pattern = parseIPPattern(raw);
  if (!pattern) return { error: addressProblem(raw) ?? '' };
  if (list.some((entry) => (parseIPPattern(entry)?.canonical ?? entry) === pattern.canonical)) {
    return { error: `${pattern.canonical} is already in the list.` };
  }
  return { value: pattern.canonical };
}

function parseStatusCode(raw: string, list: number[]): Added<number> {
  const problem = statusCodeProblem(raw);
  if (problem) return { error: problem };
  const code = Number(raw);
  if (list.includes(code)) return { error: `${code} is already in the list.` };
  return { value: code };
}

/** Text that passes `check`, once. `ignoreCase` for names that mean the same in any case. */
function parseText(raw: string, list: string[], check: (raw: string) => Problem, ignoreCase = false): Added<string> {
  const problem = check(raw);
  if (problem) return { error: problem };
  const same = (a: string, b: string) => (ignoreCase ? a.toLowerCase() === b.toLowerCase() : a === b);
  if (list.some((entry) => same(entry, raw))) return { error: `${raw} is already in the list.` };
  return { value: raw };
}

/** A list the user adds to and removes from, one value at a time. */
function ListEditor<T extends string | number>({
  label,
  description,
  placeholder,
  numeric = false,
  addLabel,
  removeLabel,
  empty,
  items,
  parse,
  onChange,
}: {
  label: string;
  description?: ReactNode;
  placeholder: string;
  numeric?: boolean;
  addLabel: string;
  removeLabel: (item: T) => string;
  empty: string;
  items: T[];
  parse: (raw: string, items: T[]) => Added<T>;
  onChange: (items: T[]) => void;
}) {
  const [draft, setDraft] = useState('');
  const [error, setError] = useState<string | null>(null);
  const input = useRef<HTMLInputElement>(null);

  const add = (event: FormEvent) => {
    event.preventDefault();
    const added = parse(draft.trim(), items);
    if ('error' in added) {
      setError(added.error);
      input.current?.focus();
      return;
    }
    setError(null);
    setDraft('');
    onChange([...items, added.value]);
  };

  return (
    <div className="flex flex-col gap-2">
      <form onSubmit={add} noValidate>
        <Field label={label} description={description} error={error ?? undefined}>
          <div className="flex items-center gap-2">
            <Input
              ref={input}
              className="min-w-0 flex-1"
              inputMode={numeric ? 'numeric' : undefined}
              value={draft}
              placeholder={placeholder}
              onChange={(event) => {
                setDraft(event.target.value);
                setError(null);
              }}
              onBlur={(event) => {
                const raw = event.target.value.trim();
                if (raw === '' || event.relatedTarget instanceof HTMLButtonElement) return;
                const added = parse(raw, items);
                if ('error' in added) setError(added.error);
              }}
            />
            <Button type="submit" appearance="secondary" startIcon={Plus} aria-label={addLabel}>
              Add
            </Button>
          </div>
        </Field>
      </form>
      {items.length === 0 ? (
        <p className="text-sm text-content-subtle">{empty}</p>
      ) : (
        <ul className="flex flex-wrap gap-2" aria-label={label}>
          {items.map((item) => (
            <li
              key={item}
              className="flex max-w-full items-center gap-1 rounded-input border border-surface-border py-0.5 pr-0.5 pl-2"
            >
              <span className="min-w-0 font-mono text-sm break-all text-content-primary">{item}</span>
              <Button
                appearance="ghost"
                size="small"
                startIcon={X}
                aria-label={removeLabel(item)}
                onClick={() => onChange(items.filter((other) => other !== item))}
              />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

export default function FilterSettingsPage() {
  const { settings, updateSettings, resetSettings, addCustomCondition, removeCustomCondition, updateCustomCondition } = useFilters();
  const user = useSession().user;
  const [formOpen, setFormOpen] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const savedTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  const showSaved = () => {
    setSaved(true);
    clearTimeout(savedTimer.current);
    savedTimer.current = setTimeout(() => setSaved(false), 2000);
  };
  const save = (changes: Parameters<typeof updateSettings>[0]) => {
    updateSettings(changes);
    showSaved();
  };
  const proxy = settings.proxySettings;
  const saveProxy = (changes: Partial<typeof proxy>) => save({ proxySettings: { ...proxy, ...changes } });

  const editing = settings.customConditions.find((c) => c.id === editingId) ?? null;
  const closeForm = () => {
    setEditingId(null);
    setFormOpen(false);
  };
  const submitCondition = (condition: FilterCondition) => {
    if (editingId) updateCustomCondition(editingId, condition);
    else addCustomCondition(condition);
    closeForm();
    showSaved();
  };

  return (
    <DashboardShell title="Log filters and settings">
      <div className="mx-auto flex w-full max-w-4xl flex-col gap-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p className="text-content-subtle">Choose which log records the dashboard shows.</p>
          <div className="flex items-center">
            <span role="status">
              {saved && (
                <Badge color="green" startIcon={Save} className="mr-3">
                  Saved
                </Badge>
              )}
            </span>
            <ConfirmDialog
              trigger={
                <Button appearance="secondary" startIcon={RefreshCw}>
                  Reset all
                </Button>
              }
              title="Reset all filter settings?"
              description="Every filter on this page goes back to its default. Your saved filters stay. This can’t be undone."
              confirmLabel="Reset all"
              onConfirm={async () => {
                resetSettings();
                closeForm();
                showSaved();
              }}
            />
          </div>
        </div>

        <Section
          id="conditions"
          title="Filter conditions"
          description="Hide matching requests, or show only them: by address or range (IPv4 or IPv6), status code or class, response time, service, router, path, user agent, country, or requests with no router or service."
          action={
            <Button
              startIcon={Plus}
              aria-expanded={formOpen}
              onClick={() => {
                setEditingId(null);
                setFormOpen(!formOpen);
              }}
            >
              New filter
            </Button>
          }
        >
          {formOpen && (
            <div className="rounded-container-inner border border-surface-border bg-surface-background-subtle p-4">
              <FilterBuilder
                key={editingId ?? 'new'}
                existing={settings.customConditions}
                editing={editing}
                onSubmit={submitCondition}
                onCancel={closeForm}
              />
            </div>
          )}
          {settings.customConditions.length === 0 ? (
            <p className="text-sm text-content-subtle">No filter conditions defined</p>
          ) : (
            <ul className="flex flex-col gap-3" aria-label="Filter conditions">
              {settings.customConditions.map((condition) => (
                <li
                  key={condition.id}
                  className="flex flex-wrap items-start justify-between gap-3 rounded-container-inner border border-surface-border p-4"
                >
                  <div className="flex min-w-0 flex-1 flex-col gap-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <h3 className="font-semibold text-content-emphasized">{condition.name}</h3>
                      <Badge color={condition.mode === 'include' ? 'blue' : 'red'}>
                        {condition.mode === 'include' ? 'Show only' : 'Hide'}
                      </Badge>
                      {!condition.enabled && <Badge>Off</Badge>}
                    </div>
                    <p className="font-mono text-sm break-words text-content-subtle">{describeCondition(condition)}</p>
                    {condition.description && <p className="text-sm text-content-subtle">{condition.description}</p>}
                  </div>
                  <div className="flex items-center gap-2">
                    <Checkbox
                      aria-label={`${condition.name} on`}
                      checked={condition.enabled}
                      onCheckedChange={(enabled) => {
                        updateCustomCondition(condition.id, { enabled });
                        showSaved();
                      }}
                    />
                    <Button
                      appearance="ghost"
                      startIcon={Pencil}
                      aria-label={`Edit ${condition.name}`}
                      onClick={() => {
                        setEditingId(condition.id);
                        setFormOpen(true);
                      }}
                    />
                    <Button
                      appearance="ghost"
                      startIcon={Trash2}
                      aria-label={`Delete ${condition.name}`}
                      onClick={() => {
                        removeCustomCondition(condition.id);
                        if (editingId === condition.id) closeForm();
                        showSaved();
                      }}
                    />
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Section>

        <Section
          id="saved"
          title="Saved filters"
          description="Named sets of filter conditions and hidden services. They are kept for your account in this browser; the default set applies when you sign in."
        >
          <SavedFilterMenu
            userId={user?.id}
            current={{ customConditions: settings.customConditions, hiddenServices: settings.hiddenServices }}
            onApply={save}
          />
        </Section>

        <Section id="addresses" title="IP address filtering" description="Leave out requests by the address they came from.">
          <div className="flex flex-col gap-2">
            <Checkbox
              inContainer
              label="Exclude unknown IPs"
              checked={settings.excludeUnknownIPs}
              onCheckedChange={(excludeUnknownIPs) => save({ excludeUnknownIPs })}
            />
            <Checkbox
              inContainer
              label="Exclude private IPs"
              description="Private, loopback, link-local, carrier-grade NAT and IPv6 unique-local addresses, such as 10.0.0.0/8 and fd00::/8."
              checked={settings.excludePrivateIPs}
              onCheckedChange={(excludePrivateIPs) => save({ excludePrivateIPs })}
            />
            <Checkbox
              inContainer
              label="Exclude unknown routers and services"
              checked={settings.excludeUnknownRoutersServices}
              onCheckedChange={(excludeUnknownRoutersServices) => save({ excludeUnknownRoutersServices })}
            />
          </div>
          <ListEditor
            label="Excluded IP addresses"
            placeholder="203.0.113.7 or 2001:db8::/32"
            addLabel="Add address to exclude"
            removeLabel={(ip) => `Stop excluding ${ip}`}
            empty="No IPs excluded"
            items={settings.excludedIPs}
            parse={parseAddress}
            onChange={(excludedIPs) => save({ excludedIPs })}
          />
          <ListEditor
            label="Internal IP ranges"
            description="Left out while “Hide internal” is on in the dashboard’s header."
            placeholder="10.0.0.0/8 or fd00::/8"
            addLabel="Add internal range"
            removeLabel={(range) => `Remove internal range ${range}`}
            empty="No internal IP ranges defined"
            items={settings.internalIPRanges}
            parse={parseAddress}
            onChange={(internalIPRanges) => save({ internalIPRanges })}
          />
        </Section>

        <Section
          id="proxy"
          title="Proxy and real IP detection"
          description="Where to find the client’s real address when a proxy sits in front of Traefik. Headers are checked in this order: CF-Connecting-IP, X-Real-IP, X-Forwarded-For, then your own. Traefik only logs the headers its access log is set to keep."
        >
          <div className="flex flex-col gap-2">
            <Checkbox
              inContainer
              label="Replace client IP with real IP"
              description="Show the detected address in place of the one Traefik logged."
              checked={proxy.replaceClientIP}
              onCheckedChange={(replaceClientIP) => saveProxy({ replaceClientIP })}
            />
            <Checkbox
              inContainer
              label="Cloudflare headers"
              description="CF-Connecting-IP"
              checked={proxy.enableCFHeaders}
              onCheckedChange={(enableCFHeaders) => saveProxy({ enableCFHeaders })}
            />
            <Checkbox
              inContainer
              label="X-Forwarded-For"
              description="Standard proxy header"
              checked={proxy.enableXForwardedFor}
              onCheckedChange={(enableXForwardedFor) => saveProxy({ enableXForwardedFor })}
            />
            <Checkbox
              inContainer
              label="X-Real-IP"
              description="Nginx proxy header"
              checked={proxy.enableXRealIP}
              onCheckedChange={(enableXRealIP) => saveProxy({ enableXRealIP })}
            />
          </div>
          <ListEditor
            label="Custom proxy headers"
            placeholder="X-Custom-IP"
            addLabel="Add proxy header"
            removeLabel={(header) => `Remove header ${header}`}
            empty="No custom headers"
            items={proxy.customHeaders}
            parse={(raw, list) => parseText(raw, list, headerNameProblem, true)}
            onChange={(customHeaders) => saveProxy({ customHeaders })}
          />
        </Section>

        <Section id="requests" title="Status codes, paths and bots" description="Leave out requests by their answer, their path or who sent them.">
          <Checkbox
            inContainer
            label="Exclude bots and crawlers"
            description="By common bot user agents, such as GoogleBot and BingBot."
            checked={settings.excludeBots}
            onCheckedChange={(excludeBots) => save({ excludeBots })}
          />
          <ListEditor
            label="Excluded status codes"
            placeholder="404"
            numeric
            addLabel="Add status code to exclude"
            removeLabel={(code) => `Stop excluding ${code}`}
            empty="No status codes excluded"
            items={settings.excludeStatusCodes}
            parse={parseStatusCode}
            onChange={(excludeStatusCodes) => save({ excludeStatusCodes })}
          />
          <ListEditor
            label="Excluded paths"
            placeholder="/health"
            addLabel="Add path to exclude"
            removeLabel={(path) => `Stop excluding ${path}`}
            empty="No paths excluded"
            items={settings.excludePaths}
            parse={(raw, list) => parseText(raw, list, pathProblem)}
            onChange={(excludePaths) => save({ excludePaths })}
          />
        </Section>

        <Section
          id="hidden-services"
          title="Hidden services"
          description="Requests to these services are left out of the Clients, Geography and Logs sections, such as a health checker you already know about."
        >
          <ListEditor
            label="Hidden services"
            placeholder="uptime-probe@docker"
            addLabel="Add service to hide"
            removeLabel={(service) => `Show service ${service} again`}
            empty="No services hidden"
            items={settings.hiddenServices}
            parse={(raw, list) => parseText(raw, list, traefikNameProblem, true)}
            onChange={(hiddenServices) => save({ hiddenServices })}
          />
        </Section>

        <Section id="how" title="How filters work">
          <ul className="flex list-disc flex-col gap-1 pl-5 text-sm text-content-subtle">
            <li>
              Filters apply in this browser to the records it holds: Logs, the live feed and the client address list. All
              other figures count every request in the range.
            </li>
            <li>
              Changes are saved as you make them and cleared at sign-out. Save a set under Saved filters to keep it for your
              next sign-in.
            </li>
            <li>
              “Hide internal” leaves out the dashboard’s and agent’s own requests (paths and services set by the server) and
              the internal ranges listed here.
            </li>
          </ul>
        </Section>
      </div>
    </DashboardShell>
  );
}
