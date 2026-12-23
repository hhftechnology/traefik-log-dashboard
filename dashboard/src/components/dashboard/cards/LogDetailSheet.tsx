'use client';

import { memo } from 'react';
import { Drawer } from '@/yads/components/Drawer';
import { Badge } from '@/yads/components/Badge';
import { httpMethodHue, httpStatusHue } from '@/utils/status-badge';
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

function Field({ label, value }: { label: string; value: string | number | undefined }) {
  if (!value && value !== 0) return null;
  return (
    <div className="flex items-start justify-between gap-4 py-1.5">
      <span className="text-xs text-content-subtle shrink-0">{label}</span>
      <span className="text-xs font-mono text-right break-all">{String(value)}</span>
    </div>
  );
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div>
      <h3 className="text-xs font-semibold uppercase tracking-wide text-content-subtle mb-2">{title}</h3>
      <div className="rounded-container-inner border border-surface-border bg-surface-background-subtle px-3 py-1">
        {children}
      </div>
    </div>
  );
}

function LogDetailSheet({ log, open, onOpenChange }: LogDetailSheetProps) {
  if (!log) return null;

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

        <div className="space-y-4 mt-6">
          <Section title="Request">
            <Field label="Method" value={log.RequestMethod} />
            <Field label="Path" value={log.RequestPath} />
            <Field label="Host" value={log.RequestHost} />
            <Field label="Protocol" value={log.RequestProtocol} />
            <Field label="Scheme" value={log.RequestScheme} />
            <Field label="Port" value={log.RequestPort} />
            <Field label="Content Size" value={log.RequestContentSize ? `${log.RequestContentSize} bytes` : undefined} />
          </Section>

          <Section title="Response">
            <Field label="Status" value={log.DownstreamStatus} />
            <Field label="Duration" value={formatDuration(log.Duration)} />
            <Field label="Content Size" value={log.DownstreamContentSize ? `${(log.DownstreamContentSize / 1024).toFixed(1)} KB` : undefined} />
            <Field label="Content Type" value={log["downstream_Content-Type"]} />
          </Section>

          <Section title="Routing">
            <Field label="Router" value={log.RouterName} />
            <Field label="Service" value={log.ServiceName} />
            <Field label="Service Address" value={log.ServiceAddr} />
            <Field label="Service URL" value={log.ServiceURL} />
            <Field label="Entry Point" value={log.entryPointName} />
          </Section>

          <Section title="Client">
            <Field label="Address" value={log.ClientAddr} />
            <Field label="Host" value={log.ClientHost} />
            <Field label="Port" value={log.ClientPort} />
            <Field label="Username" value={log.ClientUsername} />
            <Field label="Country" value={log.geoCountry} />
            <Field label="City" value={log.geoCity} />
          </Section>

          <Section title="Timing">
            <Field label="Start (Local)" value={log.StartLocal} />
            <Field label="Start (UTC)" value={log.StartUTC} />
            <Field label="Duration" value={formatDuration(log.Duration)} />
          </Section>
        </div>
        </Drawer.Body>
      </Drawer.Popup>
    </Drawer>
  );
}

export default memo(LogDetailSheet);
