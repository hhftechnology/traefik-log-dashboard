// Release information for administrators (T23.3, #227): what runs here, what
// the latest release is, whether anything is below its minimum safe release,
// and the commands to move to it, as text to copy. The card reads the update
// checker's status (T23.2) and can ask for a check now; it never runs,
// downloads or applies anything, and makes no request but those two.
import { useRef, useState, type ReactNode } from 'react';
import { Check, Copy, RefreshCw } from 'lucide-react';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Table, type TableColumn } from '@/yads/components/Table';
import { ApiError, errorText } from '@/api/client';
import { getReleaseStatus, refreshReleaseStatus, type ReleaseStatus } from '@/api/releases';
import { AccountSection } from '@/components/account/AccountSection';
import { formatWhen } from '@/components/account/format';
import { useApiResource } from '@/hooks/useApiResource';
import { useMountEffect } from '@/hooks/useMountEffect';
import {
  STATE_LABEL,
  age,
  checkNotice,
  cooldownLeft,
  releaseLink,
  safetyWarnings,
  upgradeCommands,
  versionRows,
  waitText,
  type RowState,
  type UpgradeCommand,
  type VersionRow,
} from '@/utils/release-info';

export interface ReleaseInfoCardProps {
  /** settings:write: may ask for a check now. Without it the card is read-only. */
  canRefresh: boolean;
  load?: (signal: AbortSignal) => Promise<ReleaseStatus>;
  refresh?: () => Promise<ReleaseStatus>;
  now?: () => number;
}

const STATE_COLOR: Record<RowState, 'green' | 'blue' | 'red' | 'neutral'> = {
  current: 'green',
  update: 'blue',
  unsafe: 'red',
  unknown: 'neutral',
};

const NOT_KNOWN = 'Not known';

function Version({ value }: { value: string | null }) {
  return value ? <span className="font-mono">{value}</span> : <span className="text-content-subtle">{NOT_KNOWN}</span>;
}

const columns: TableColumn<VersionRow>[] = [
  { key: 'component', header: 'Component', renderCell: (row) => row.component },
  {
    key: 'installed',
    header: 'Installed',
    renderCell: (row) =>
      row.installed ? (
        <span className="font-mono">{row.installed}</span>
      ) : (
        <span className="text-content-subtle">{row.installedNote ?? NOT_KNOWN}</span>
      ),
  },
  { key: 'available', header: 'Available', renderCell: (row) => <Version value={row.available} /> },
  { key: 'minimumSafe', header: 'Minimum safe', renderCell: (row) => <Version value={row.minimumSafe} /> },
  {
    key: 'state',
    header: 'Status',
    renderCell: (row) => <Badge color={STATE_COLOR[row.state]}>{STATE_LABEL[row.state]}</Badge>,
  },
];

function loadError(error: unknown): string {
  if (error instanceof ApiError && error.status === 403) return 'You don’t have permission to see release information.';
  return errorText(error, 'Couldn’t read the release information. Try again in a moment.');
}

/** One command as text, with a button that copies it. Nothing is ever run. */
function CommandBlock({ command }: { command: UpgradeCommand }) {
  const [state, setState] = useState<'idle' | 'copied' | 'manual'>('idle');
  const code = useRef<HTMLElement>(null);

  const selectText = () => {
    const element = code.current;
    const selection = window.getSelection();
    if (!element || !selection) return;
    const range = document.createRange();
    range.selectNodeContents(element);
    selection.removeAllRanges();
    selection.addRange(range);
  };

  const copy = async () => {
    try {
      if (!navigator.clipboard) throw new Error('no clipboard');
      await navigator.clipboard.writeText(command.text);
      setState('copied');
      window.setTimeout(() => setState('idle'), 2000);
    } catch {
      // Without a secure context there is no clipboard: select the text so
      // the operator can copy it by hand.
      selectText();
      setState('manual');
    }
  };

  const labelId = `release-command-${command.id}`;
  return (
    <div role="group" aria-labelledby={labelId} className="flex flex-col gap-1.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 id={labelId} className="text-sm font-semibold text-content-emphasized">
          {command.label}
        </h4>
        <Button
          appearance="secondary"
          size="small"
          startIcon={state === 'copied' ? Check : Copy}
          aria-label={`${state === 'copied' ? 'Copied' : 'Copy'} ${command.label}`}
          onClick={copy}
        >
          {state === 'copied' ? 'Copied' : 'Copy'}
        </Button>
      </div>
      <pre className="whitespace-pre-wrap break-all rounded-button bg-surface-background-subtle p-2 font-mono text-sm text-content-primary">
        <code ref={code}>{command.text}</code>
      </pre>
      <p className="text-xs text-content-subtle">{command.hint}</p>
      {state === 'manual' && (
        <p className="text-xs text-content-primary">Copying is not available here. The text is selected: press Ctrl+C or ⌘C.</p>
      )}
    </div>
  );
}

export function ReleaseInfoCard({ canRefresh, load = getReleaseStatus, refresh = refreshReleaseStatus, now = Date.now }: ReleaseInfoCardProps) {
  const status = useApiResource(load);
  const [refreshing, setRefreshing] = useState(false);
  const [announcement, setAnnouncement] = useState<string | null>(null);
  const [refusedUntil, setRefusedUntil] = useState<string | null>(null);
  // Re-renders the card while it is open, so the cooldown and the age of the
  // last check count down without a reload.
  const [, setTick] = useState(0);
  useMountEffect(() => {
    const timer = window.setInterval(() => setTick((n) => n + 1), 10_000);
    return () => window.clearInterval(timer);
  });

  const data = status.data;
  const at = now();

  const onRefresh = async () => {
    setRefreshing(true);
    setAnnouncement(null);
    try {
      const next = await refresh();
      status.setData(next);
      setRefusedUntil(null);
      if (next.failure) setAnnouncement('The check did not finish. See the message above.');
      else if (next.updateAvailable === true && next.latest) setAnnouncement(`Checked for updates. ${next.latest.version} is available.`);
      else if (next.updateAvailable === false) setAnnouncement('Checked for updates. This dashboard is up to date.');
      else setAnnouncement('Checked for updates.');
    } catch (err) {
      if (err instanceof ApiError && err.status === 429) {
        const retryAt = typeof err.details?.retryAt === 'string' ? err.details.retryAt : null;
        setRefusedUntil(retryAt);
        const left = cooldownLeft(retryAt, now());
        setAnnouncement(left > 0 ? `Updates were checked moments ago. Check again in ${waitText(left)}.` : 'Updates were checked moments ago. Try again later.');
      } else if (err instanceof ApiError && err.status === 409 && err.code === 'update_checks_off') {
        setAnnouncement('Update checks are turned off on this server.');
        void status.reload();
      } else {
        setAnnouncement(errorText(err));
      }
    } finally {
      setRefreshing(false);
    }
  };

  let refreshButton: ReactNode = null;
  if (canRefresh && data && !data.disabled) {
    const wait = Math.max(cooldownLeft(data.retryAt, at), cooldownLeft(refusedUntil, at));
    const busy = refreshing || data.checking;
    const label = busy ? 'Checking for updates' : wait > 0 ? `Check again in ${waitText(wait)}` : 'Check for updates';
    refreshButton = (
      <Button appearance="secondary" startIcon={RefreshCw} disabled={busy || wait > 0} onClick={onRefresh}>
        {label}
      </Button>
    );
  }

  let line = 'Loading release information…';
  if (data) {
    if (refreshing || data.checking) line = 'Checking for updates…';
    else if (announcement) line = announcement;
    else if (data.disabled) line = 'Update checks are off.';
    else if (data.lastSuccess) line = `Last checked ${age(data.lastSuccess, at)} ago.`;
    else line = 'Not checked yet.';
  } else if (status.error) {
    line = loadError(status.error);
  }

  const notice = data ? checkNotice(data, at) : null;
  const warnings = data ? safetyWarnings(data) : [];
  const latest = data?.latest ?? null;
  const link = releaseLink(latest);
  const commands = upgradeCommands(latest);

  return (
    <AccountSection
      id="release-info"
      title="Releases"
      description="The release running here, the latest release and how to move to it. Commands are text to copy; nothing is run from this page."
      action={refreshButton}
    >
      <p data-testid="release-check-status" role="status" aria-live="polite" className="text-sm text-content-primary">
        {line}
      </p>

      {status.error != null && !data && (
        <Button appearance="secondary" size="small" onClick={() => void status.reload()}>
          Try again
        </Button>
      )}

      {notice && (
        <Banner type={notice.type} title={notice.title}>
          {notice.body}
        </Banner>
      )}

      {warnings.length > 0 && (
        <Banner type="warning" title={warnings.length === 1 ? 'A component is below its minimum safe release' : 'Components are below their minimum safe release'}>
          {/* The banner sets its text in a <p>, so each warning is a line of its own, not a list. */}
          {warnings.map((warning) => (
            <span key={warning} className="block">
              {warning}
            </span>
          ))}
        </Banner>
      )}

      {data && latest && (
        <div className="flex flex-col gap-2 text-sm text-content-primary">
          <p>
            Latest release <strong className="font-mono">{latest.version}</strong>
            {latest.publishedAt ? `, published ${formatWhen(latest.publishedAt)}` : ''}.{' '}
            {link ? (
              <a className="text-content-link underline" href={link} target="_blank" rel="noopener noreferrer">
                Release notes for {latest.version} on GitHub
              </a>
            ) : (
              <span className="text-content-subtle">The release page address was not this project’s, so it is not linked.</span>
            )}
          </p>
          {latest.compatibility && <p className="whitespace-pre-line text-content-subtle">{latest.compatibility}</p>}
        </div>
      )}

      {data && data.upstreamTraefik && (
        <p data-testid="upstream-traefik" className="flex flex-wrap items-center gap-2 text-sm text-content-primary">
          <span>
            Latest Traefik release: <strong className="font-mono">{data.upstreamTraefik}</strong>
          </span>
          <Badge color="neutral">External</Badge>
          <span className="text-content-subtle">
            Upgrading Traefik is separate from this project’s releases
            {latest?.traefikTested ? `; ${latest.version} was tested with ${latest.traefikTested}` : ''}.
          </span>
        </p>
      )}

      {data && <Table label="Versions" columns={columns} data={versionRows(data)} idKey="key" />}

      {commands.length > 0 && (
        <section aria-labelledby="release-commands-title" className="flex flex-col gap-3">
          <h3 id="release-commands-title" className="text-base font-semibold text-content-emphasized">
            Move to {latest?.version}
          </h3>
          {commands.map((command) => (
            <CommandBlock key={command.id} command={command} />
          ))}
        </section>
      )}
    </AccountSection>
  );
}
