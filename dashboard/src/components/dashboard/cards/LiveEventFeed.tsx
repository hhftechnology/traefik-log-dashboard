'use client';

import { memo } from 'react';
import { Radio } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Badge } from '@/yads/components/Badge';
import { httpMethodHue, httpStatusHue } from '@/utils/status-badge';
import { Table } from '@/yads/components/Table';
import type { TraefikLog } from '@/utils/types';

interface LiveEventFeedProps {
  logs: TraefikLog[];
  maxItems?: number;
}



function formatTime(dateStr: string): string {
  try {
    return new Date(dateStr).toLocaleTimeString('en-US', {
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    });
  } catch {
    return dateStr;
  }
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

  return (
    <Card className="hover:shadow-md transition-shadow">
      <CardHeader className="pb-2">
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-2">
            <div className="relative">
              <div className="w-2 h-2 bg-success rounded-full" />
              <div className="absolute inset-0 w-2 h-2 bg-success rounded-full animate-ping opacity-75" />
            </div>
            <span className="text-xs font-semibold uppercase text-success">Live</span>
          </div>
          <CardTitle className="text-sm font-semibold uppercase tracking-wide">
            Event Feed
          </CardTitle>
        </div>
      </CardHeader>
      <CardContent className="p-0">
        {recentLogs.length === 0 ? (
          <div className="flex items-center justify-center py-8 text-sm text-muted-foreground">
            <Radio className="h-5 w-5 mr-2 opacity-50" />
            Waiting for events...
          </div>
        ) : (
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
                <Table.Row key={`${log.StartLocal || log.StartUTC}-${idx}`} className="text-xs">
                  <Table.Cell className="text-muted-foreground tabular-nums py-2">
                    {formatTime(log.StartLocal || log.StartUTC)}
                  </Table.Cell>
                  <Table.Cell className="py-2">
                    <Badge color={httpMethodHue(log.RequestMethod)} className="text-[10px] px-1.5 py-0">
                      {log.RequestMethod}
                    </Badge>
                  </Table.Cell>
                  <Table.Cell className="font-mono truncate max-w-[300px] py-2" title={log.RequestPath}>
                    {log.RequestPath}
                  </Table.Cell>
                  <Table.Cell className="py-2">
                    <Badge color={httpStatusHue(log.DownstreamStatus)} className="text-[10px] px-1.5 py-0">
                      {log.DownstreamStatus}
                    </Badge>
                  </Table.Cell>
                  <Table.Cell align="right" className="text-content-subtle tabular-nums py-2">
                    {formatDuration(log.Duration)}
                  </Table.Cell>
                  <Table.Cell className="truncate max-w-[120px] text-muted-foreground py-2" title={log.ServiceName}>
                    {log.ServiceName || '-'}
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </table>
        )}
      </CardContent>
    </Card>
  );
}

export default memo(LiveEventFeed);
