'use client';

import { memo, useSyncExternalStore, type ReactNode } from 'react';
import { Drawer } from '@/yads/components/Drawer';
import { Badge } from '@/yads/components/Badge';
import { CountryLabel } from '@/components/geo/CountryFlag';
import { countryName } from '@/utils/geography';
import { CopyButton } from '@/components/account/CopyButton';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { httpMethodHue, httpStatusHue } from '@/utils/status-badge';
import { clientAddressOf, locationCache } from '@/utils/stores/location-cache';
import { logTimeText, type StreamLog } from '@/utils/utils/log-utils';
import type { TraefikLog } from '@/utils/types';

interface LogDetailSheetProps {
  log: TraefikLog | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}



function formatDuration(ns: number): string {
  if (!ns || ns === 0) return '-';
  if (ns < 1000) return `${ns}ns`;
  if (ns < 1000000) return `${(ns / 1000).toFixed(1)}µs`;
  if (ns < 1000000000) return `${(ns / 1000000).toFixed(1)}ms`;
  return `${(ns / 1000000000).toFixed(2)}s`;
}

function Field({ label, value }: { label: string; value: ReactNode }) {
  if (!value && value !== 0) return null;
  return (
    <div className="flex items-start justify-between gap-4 py-1.5">
      <span className="text-xs text-content-subtle shrink-0">{label}</span>
      <span className="text-xs font-mono text-right break-all">{value}</span>
    </div>
  );
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div>
      <h3 className="text-sm font-semibold text-content-emphasized mb-2">{title}</h3>
      <div className="rounded-container-inner border border-surface-border bg-surface-background-subtle px-3 py-1">
        {children}
      </div>
    </div>
  );
}

/** Every field of a v1 record, as the server sent it: a null is "Not logged", never 0. */
function RecordFields({ record }: { record: StreamLog['record'] }) {
  const rows: [string, string][] = [];
  for (const [key, value] of Object.entries(record)) {
    if (key === 'headers' && value && typeof value === 'object') {
      for (const [group, headers] of Object.entries(value as Record<string, Record<string, string> | undefined>)) {
        for (const [name, headerValue] of Object.entries(headers ?? {})) rows.push([`${group} ${name}`, headerValue]);
      }
      continue;
    }
    rows.push([key, value === null || value === undefined ? 'Not logged' : String(value)]);
  }
  return (
    <>
      {rows.map(([label, value]) => (
        <div key={label} className="flex items-start justify-between gap-4 py-1.5">
          <span className="text-xs text-content-subtle shrink-0">{label}</span>
          <span className="text-xs font-mono text-right break-all">{value}</span>
        </div>
      ))}
    </>
  );
}

function LogDetailSheet({ log, open, onOpenChange }: LogDetailSheetProps) {
  const { formatDateTime } = useTimeFormat();
  useSyncExternalStore(locationCache.subscribe, locationCache.getVersion, locationCache.getVersion);
  if (!log) return null;
  const record = (log as Partial<StreamLog>).record;
  const place = locationCache.get(clientAddressOf(log.ClientHost, log.ClientAddr));
  const country = log.geoCountry || place?.countryCode || undefined;
  const city = log.geoCity || place?.city || undefined;

  return (
    <Drawer open={open} onOpenChange={(next) => onOpenChange(next)}>
      <Drawer.Popup width={480}>
        <Drawer.Header>
          <span className="flex items-center gap-2">
            <Badge color={httpMethodHue(log.RequestMethod)}>{log.RequestMethod}</Badge>
            <Badge color={httpStatusHue(log.DownstreamStatus)}>{log.DownstreamStatus}</Badge>
          </span>
        </Drawer.Header>
        <Drawer.Body>
        <Drawer.Description className="font-mono text-xs break-all">{log.RequestPath}</Drawer.Description>
        <div className="mt-3 flex flex-wrap gap-2">
          <CopyButton value={log.RequestPath} label="Copy path" />
          <CopyButton value={JSON.stringify(record ?? log, null, 2)} label="Copy record" />
        </div>

        <div className="space-y-4 mt-6">
          <Section title="Request">
            <Field label="Method" value={log.RequestMethod} />
            <Field label="Path" value={log.RequestPath} />
            <Field label="Host" value={log.RequestHost} />
            <Field label="Protocol" value={log.RequestProtocol} />
            <Field label="Scheme" value={log.RequestScheme} />
            <Field label="Port" value={log.RequestPort} />
            <Field label="Content size" value={log.RequestContentSize ? `${log.RequestContentSize} bytes` : undefined} />
          </Section>

          <Section title="Response">
            <Field label="Status" value={log.DownstreamStatus} />
            <Field label="Duration" value={formatDuration(log.Duration)} />
            <Field label="Content size" value={log.DownstreamContentSize ? `${(log.DownstreamContentSize / 1024).toFixed(1)} KB` : undefined} />
            <Field label="Content type" value={log["downstream_Content-Type"]} />
          </Section>

          <Section title="Routing">
            <Field label="Router" value={log.RouterName} />
            <Field label="Service" value={log.ServiceName} />
            <Field label="Service address" value={log.ServiceAddr} />
            <Field label="Service URL" value={log.ServiceURL} />
            <Field label="Entry point" value={log.entryPointName} />
          </Section>

          <Section title="Client">
            <Field label="Address" value={log.ClientAddr} />
            <Field label="Host" value={log.ClientHost} />
            <Field label="Port" value={log.ClientPort} />
            <Field label="Username" value={log.ClientUsername} />
            <Field label="Country" value={country && <CountryLabel code={country}>{countryName(country)}</CountryLabel>} />
            <Field label="City" value={city} />
          </Section>

          <Section title="Timing">
            <Field label="Start" value={logTimeText((value) => formatDateTime(value), log)} />
            <Field label="Start (UTC)" value={log.StartUTC} />
            <Field label="Duration" value={formatDuration(log.Duration)} />
          </Section>

          {record && (
            <Section title="Every field">
              <RecordFields record={record} />
            </Section>
          )}
        </div>
        </Drawer.Body>
      </Drawer.Popup>
    </Drawer>
  );
}

export default memo(LogDetailSheet);
