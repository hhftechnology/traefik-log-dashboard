'use client';

import { memo } from 'react';
import { Radio } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { httpMethodHue, httpStatusHue } from '@/utils/status-badge';
import { Table } from '@/yads/components/Table';
import type { TraefikLog } from '@/utils/types';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';
import { useTimeFormat } from '@/hooks/useTimeFormat';
import { logRowKey, logTimeText } from '@/utils/utils/log-utils';

interface LiveEventFeedProps {
  logs: TraefikLog[];
  maxItems?: number;
}



function formatDuration(ns: number): string {
  if (!ns || ns === 0) return '-';
  if (ns < 1000) return `${ns}ns`;
  if (ns < 1000000) return `${(ns / 1000).toFixed(1)}µs`;
  if (ns < 1000000000) return `${(ns / 1000000).toFixed(1)}ms`;
  return `${(ns / 1000000000).toFixed(2)}s`;
}

function LiveEventFeed({ logs, maxItems = 10 }: LiveEventFeedProps) {
  const recentLogs = logs.slice(0, maxItems);
  const { formatTime } = useTimeFormat();

  return (
    <Card>
      <CardHeader className="pb-2">
        <div className="flex items-center gap-2">
          <CardTitle>Event feed</CardTitle>
          <Badge color="green">Live</Badge>
        </div>
      </CardHeader>
      <CardContent className="p-0">
        {recentLogs.length === 0 ? (
          <div className="flex items-center justify-center py-8 text-sm text-content-subtle">
            <Icon icon={Radio} size="large" className="mr-2 opacity-50" />
            Waiting for events…
          </div>
        ) : (
          <div tabIndex={0} role="region" aria-label="Event feed" className={cn('isolate overflow-x-auto rounded-b-container-inner', focusRing)}>
            <table className="w-full border-separate border-spacing-0 font-sans text-sm">
              <Table.Header>
                <Table.Row>
                  <Table.Head className="w-24">Time</Table.Head>
                  <Table.Head className="w-16">Method</Table.Head>
                  <Table.Head>Path</Table.Head>
                  <Table.Head className="w-16">Status</Table.Head>
                  <Table.Head align="right" className="w-20">Duration</Table.Head>
                  <Table.Head className="w-28">Service</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {recentLogs.map((log, idx) => (
                  <Table.Row key={logRowKey(log, idx)} className="text-xs">
                    <Table.Cell className="text-content-subtle tabular-nums py-2">
                      {logTimeText(formatTime, log)}
                    </Table.Cell>
                    <Table.Cell className="py-2">
                      <Badge color={httpMethodHue(log.RequestMethod)}>
                        {log.RequestMethod}
                      </Badge>
                    </Table.Cell>
                    <Table.Cell className="font-mono truncate max-w-75 py-2" title={log.RequestPath}>
                      {log.RequestPath}
                    </Table.Cell>
                    <Table.Cell className="py-2">
                      <Badge color={httpStatusHue(log.DownstreamStatus)}>
                        {log.DownstreamStatus}
                      </Badge>
                    </Table.Cell>
                    <Table.Cell align="right" className="text-content-subtle tabular-nums py-2">
                      {formatDuration(log.Duration)}
                    </Table.Cell>
                    <Table.Cell className="truncate max-w-30 text-content-subtle py-2" title={log.ServiceName}>
                      {log.ServiceName || '-'}
                    </Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </table>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

export default memo(LiveEventFeed);
