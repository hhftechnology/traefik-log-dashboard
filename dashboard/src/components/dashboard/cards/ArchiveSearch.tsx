// Search of one agent's raw request archive, for users with the
// logs:read-sensitive grant (T12.4). It says what the archive can search,
// pages with the server's token, and says plainly when the archive is off:
// past traffic is then kept only as summaries.
import { useState, type FormEvent } from 'react';
import { Search } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { Table } from '@/yads/components/Table';
import { errorText } from '@/api/client';
import { useArchiveSearch, type ArchiveFilters } from '@/hooks/useArchiveSearch';
import { useMountEffect } from '@/hooks/useMountEffect';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { formatNumber } from '@/utils/utils';

const STATUS_TEXT: Record<string, string> = {
  recording: 'Recording',
  full: 'Full: new requests are dropped until cleanup frees room',
  low_disk: 'Low disk: new requests are dropped',
  failing: 'Failing: requests could not be written',
};

/** A datetime-local value as the contract's UTC timestamp, or undefined. */
function toTimestamp(local: string): string | undefined {
  if (!local) return undefined;
  const date = new Date(local);
  return Number.isNaN(date.getTime()) ? undefined : date.toISOString();
}

export default function ArchiveSearch({ agentId }: { agentId: string }) {
  const archive = useArchiveSearch(agentId);
  const { formatTime, formatRange } = useTimeFormat();
  const [form, setForm] = useState({ from: '', to: '', status: '', method: '', host: '', pathPrefix: '', clientIp: '' });

  // The first page with no filters also says whether the archive records and what it holds.
  useMountEffect(() => {
    void archive.search({});
  });

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const filters: ArchiveFilters = {
      from: toTimestamp(form.from),
      to: toTimestamp(form.to),
      status: form.status,
      method: form.method.toUpperCase(),
      host: form.host,
      pathPrefix: form.pathPrefix,
      clientIp: form.clientIp,
    };
    void archive.search(filters);
  };
  const field = (key: keyof typeof form) => ({
    value: form[key],
    onChange: (event: { target: { value: string } }) => setForm({ ...form, [key]: event.target.value }),
  });

  const off = archive.status === 'off';
  const range = archive.range?.oldest && archive.range.newest ? formatRange(archive.range.oldest, archive.range.newest) : null;

  return (
    <Card role="region" aria-label="Search archived requests">
      <CardHeader className="pb-2">
        <CardTitle className="text-sm font-semibold uppercase tracking-wide">Archived requests</CardTitle>
        <p className="text-sm text-muted-foreground" data-testid="archive-range">
          {off
            ? 'The raw archive is off, so past requests exist only as summaries on Overview and Traffic.'
            : range
              ? `The archive holds requests from ${range}.${archive.status && archive.status !== 'recording' ? ` ${STATUS_TEXT[archive.status]}.` : ''}`
              : archive.phase === 'ready'
                ? 'The archive holds no requests yet; past traffic exists only as summaries.'
                : 'Checking what the archive holds…'}
        </p>
      </CardHeader>
      <CardContent className="space-y-4">
        {!off && (
          <form onSubmit={submit} className="grid grid-cols-1 gap-3 md:grid-cols-4" aria-label="Archive filters">
            <Field label="From">
              <Input type="datetime-local" {...field('from')} />
            </Field>
            <Field label="To">
              <Input type="datetime-local" {...field('to')} />
            </Field>
            <Field label="Status" description="A code such as 404 or a class such as 5xx.">
              <Input pattern="[1-5]([0-9]{2}|xx)" {...field('status')} />
            </Field>
            <Field label="Method">
              <Input {...field('method')} />
            </Field>
            <Field label="Host">
              <Input {...field('host')} />
            </Field>
            <Field label="Path starts with">
              <Input placeholder="/" {...field('pathPrefix')} />
            </Field>
            <Field label="Client address">
              <Input {...field('clientIp')} />
            </Field>
            <div className="flex items-end">
              <Button type="submit" startIcon={Search} disabled={archive.phase === 'loading'}>
                Search archive
              </Button>
            </div>
          </form>
        )}
        {archive.error && (
          <Banner type="danger" title="The search failed">
            {errorText(archive.error)}
          </Banner>
        )}
        {!off && archive.phase !== 'idle' && (
          <>
            <table className="w-full border-separate border-spacing-0 font-sans text-sm" aria-label="Archived requests">
              <Table.Header>
                <Table.Row>
                  <Table.Head>Time</Table.Head>
                  <Table.Head>Method</Table.Head>
                  <Table.Head>Path</Table.Head>
                  <Table.Head>Status</Table.Head>
                  <Table.Head align="right">Duration</Table.Head>
                  <Table.Head>Service</Table.Head>
                  <Table.Head>Client</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {archive.items.length === 0 ? (
                  <Table.Row>
                    <Table.Cell colSpan={7} className="h-16 text-center text-content-subtle">
                      {archive.phase === 'loading' ? 'Searching…' : 'No archived requests match.'}
                    </Table.Cell>
                  </Table.Row>
                ) : (
                  archive.items.map((item) => (
                    <Table.Row key={item.id}>
                      <Table.Cell className="tabular-nums">{formatTime(item.time)}</Table.Cell>
                      <Table.Cell>{item.method ?? '—'}</Table.Cell>
                      <Table.Cell className="font-mono text-xs break-all">
                        {item.path ?? '—'}
                        {item.queryString ? `?${item.queryString}` : ''}
                      </Table.Cell>
                      <Table.Cell>{item.status ?? '—'}</Table.Cell>
                      <Table.Cell align="right" className="tabular-nums">
                        {item.durationMs === null ? '—' : `${item.durationMs} ms`}
                      </Table.Cell>
                      <Table.Cell>{item.service ?? '—'}</Table.Cell>
                      <Table.Cell className="font-mono text-xs">{item.clientIp ?? '—'}</Table.Cell>
                    </Table.Row>
                  ))
                )}
              </Table.Body>
            </table>
            <div className="flex items-center gap-3 text-xs text-muted-foreground">
              <span>{`${formatNumber(archive.items.length)} shown`}</span>
              {archive.nextCursor && (
                <Button appearance="secondary" size="small" onClick={() => void archive.more()} disabled={archive.phase === 'loading'}>
                  Load more
                </Button>
              )}
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
