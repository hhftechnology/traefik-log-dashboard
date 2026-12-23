// dashboard/components/AgentHealthDashboard.tsx
'use client';

import React, { useState } from 'react';
import { useAgents } from '@/utils/contexts/AgentContext';
import { useAgentHealth } from '@/hooks/useAgentHealth';
import { Badge } from '@/yads/components/Badge';
import { Button } from '@/yads/components/Button';
import {
  Server,
  Clock,
  TrendingUp,
  AlertTriangle,
  CheckCircle2,
  XCircle,
  RefreshCw,
  Zap,
} from 'lucide-react';

export default function AgentHealthDashboard() {
  const { agents } = useAgents();
  const [autoRefresh, setAutoRefresh] = useState(false);

  // PERFORMANCE FIX: Increased interval from 30s to 5min to reduce load
  const {
    healthMetrics,
    isMonitoring,
    checkAllAgents,
    getOverallHealth,
    getUnhealthyAgents,
  } = useAgentHealth({
    checkInterval: 300000, // 5 minutes (was 30 seconds)
    enableAutoCheck: autoRefresh,
      onStatusChange: (agentId, isOnline) => {
      if (import.meta.env.DEV) {
        console.warn(`Agent ${agentId} status changed to ${isOnline ? 'online' : 'offline'}`);
      }
    },
  });

  // SAFETY FIX: Add error boundary for health metrics calculation
  const overallHealth = React.useMemo(() => {
    try {
      return getOverallHealth();
    } catch (error) {
      console.error('Failed to calculate overall health:', error);
      return {
        totalAgents: agents.length,
        onlineAgents: 0,
        offlineAgents: agents.length,
        averageResponseTime: 0,
        overallUptime: 0,
      };
    }
  }, [getOverallHealth, agents.length]);

  const unhealthyAgents = React.useMemo(() => {
    try {
      return getUnhealthyAgents();
    } catch (error) {
      console.error('Failed to get unhealthy agents:', error);
      return [];
    }
  }, [getUnhealthyAgents]);

  const getStatusBadge = (isOnline: boolean) => {
    return isOnline ? (
      <Badge color="green">Online</Badge>
    ) : (
      <Badge color="red">Offline</Badge>
    );
  };

  const getUptimeColor = (uptime: number) => {
    if (uptime >= 99) return 'text-success';
    if (uptime >= 95) return 'text-warning';
    return 'text-destructive';
  };

  const getResponseTimeColor = (responseTime: number) => {
    if (responseTime < 1000) return 'text-success';
    if (responseTime < 3000) return 'text-warning';
    return 'text-destructive';
  };

  return (
    <div className="space-y-6">
      {/* Overall Health Stats */}
      <div className="grid grid-cols-1 md:grid-cols-4 gap-4">
        <div className="bg-card border border-border rounded-lg p-6 shadow-sm hover:border-primary/50 transition-colors">
          <div className="flex items-center justify-between mb-2">
            <Server className="w-5 h-5 text-muted-foreground" />
            <Badge color="neutral">{overallHealth.totalAgents}</Badge>
          </div>
          <div className="text-2xl font-bold text-foreground mb-1">
            {overallHealth.totalAgents}
          </div>
          <div className="text-sm text-muted-foreground">Total Agents</div>
        </div>

        <div className="bg-card border border-border rounded-lg p-6 shadow-sm hover:border-primary/50 transition-colors">
          <div className="flex items-center justify-between mb-2">
            <CheckCircle2 className="w-5 h-5 text-success" />
            <Badge color="green">{overallHealth.onlineAgents}</Badge>
          </div>
          <div className="text-2xl font-bold text-foreground mb-1">
            {overallHealth.onlineAgents}
          </div>
          <div className="text-sm text-muted-foreground">Online</div>
        </div>

        <div className="bg-card border border-border rounded-lg p-6 shadow-sm hover:border-primary/50 transition-colors">
          <div className="flex items-center justify-between mb-2">
            <XCircle className="w-5 h-5 text-destructive" />
            <Badge color="red">{overallHealth.offlineAgents}</Badge>
          </div>
          <div className="text-2xl font-bold text-foreground mb-1">
            {overallHealth.offlineAgents}
          </div>
          <div className="text-sm text-muted-foreground">Offline</div>
        </div>

        <div className="bg-card border border-border rounded-lg p-6 shadow-sm hover:border-primary/50 transition-colors">
          <div className="flex items-center justify-between mb-2">
            <TrendingUp className="w-5 h-5 text-primary" />
            <Badge color="neutral">{overallHealth.overallUptime.toFixed(1)}%</Badge>
          </div>
          <div className="text-2xl font-bold text-foreground mb-1">
            {(overallHealth?.overallUptime ?? 0).toFixed(1)}%
          </div>
          <div className="text-sm text-muted-foreground">Overall Uptime</div>
        </div>
      </div>

      {/* Controls */}
      <div className="flex items-center justify-between">
        <h3 className="text-lg font-semibold text-foreground">
          Agent Health Metrics
        </h3>
        <div className="flex items-center gap-3">
          <label className="flex items-center gap-2 text-sm text-muted-foreground cursor-pointer">
            <input
              type="checkbox"
              checked={autoRefresh}
              onChange={(e) => setAutoRefresh(e.target.checked)}
              className="rounded border-input text-primary focus:ring-primary"
            />
            Auto-refresh (5min)
          </label>
          <Button
            onClick={() => checkAllAgents()}
            appearance="secondary"
            size="small"
            disabled={isMonitoring}
            className="gap-2"
          >
            <RefreshCw className={`w-4 h-4 ${isMonitoring ? 'animate-spin' : ''}`} />
            Refresh Now
          </Button>
        </div>
      </div>

      {/* Unhealthy Agents Alert */}
      {unhealthyAgents.length > 0 && (
        <div className="bg-destructive-muted border border-destructive/30 rounded-lg p-4">
          <div className="flex items-start gap-3">
            <AlertTriangle className="w-5 h-5 text-destructive mt-0.5" />
            <div>
              <h4 className="font-semibold text-destructive mb-1">
                {unhealthyAgents.length} Unhealthy Agent(s) Detected
              </h4>
              <p className="text-sm text-destructive/80">
                The following agents are experiencing issues:
              </p>
              <ul className="mt-2 space-y-1">
                {unhealthyAgents.map((metric) => {
                  const agent = agents.find(a => a.id === metric.agentId);
                  return (
                    <li key={metric.agentId} className="text-sm text-destructive/80">
                      • <span className="font-medium">{agent?.name || metric.agentId}</span>
                      {!metric.isOnline && ' - Offline'}
                      {metric.consecutiveFailures > 0 && ` - ${metric.consecutiveFailures} consecutive failures`}
                      {metric.responseTime > 5000 && ` - High response time (${metric.responseTime}ms)`}
                    </li>
                  );
                })}
              </ul>
            </div>
          </div>
        </div>
      )}

      {/* Agent Details Table */}
      <div className="bg-card border border-border rounded-lg overflow-hidden shadow-sm">
        <div className="overflow-x-auto">
          <table className="w-full">
            <thead className="bg-muted border-b border-border">
              <tr>
                <th className="px-6 py-3 text-left text-xs font-medium text-foreground uppercase tracking-wider">
                  Agent
                </th>
                <th className="px-6 py-3 text-left text-xs font-medium text-foreground uppercase tracking-wider">
                  Status
                </th>
                <th className="px-6 py-3 text-left text-xs font-medium text-foreground uppercase tracking-wider">
                  Response Time
                </th>
                <th className="px-6 py-3 text-left text-xs font-medium text-foreground uppercase tracking-wider">
                  Uptime
                </th>
                <th className="px-6 py-3 text-left text-xs font-medium text-foreground uppercase tracking-wider">
                  Last Checked
                </th>
                <th className="px-6 py-3 text-left text-xs font-medium text-foreground uppercase tracking-wider">
                  Failures
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {agents.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-6 py-8 text-center text-muted-foreground">
                    No agents configured
                  </td>
                </tr>
              ) : (
                agents.map((agent) => {
                  const metric = healthMetrics[agent.id];
                  return (
                    <tr key={agent.id} className="hover:bg-accent transition-colors">
                      <td className="px-6 py-4 whitespace-nowrap">
                        <div className="flex items-center gap-3">
                          <Server className="w-4 h-4 text-muted-foreground" />
                          <div>
                            <div className="text-sm font-medium text-foreground">
                              {agent.name}
                            </div>
                            <div className="text-xs text-muted-foreground">
                              {agent.id}
                            </div>
                          </div>
                        </div>
                      </td>
                      <td className="px-6 py-4 whitespace-nowrap">
                        {metric ? (
                          getStatusBadge(metric.isOnline)
                        ) : (
                          <Badge color="neutral">Unknown</Badge>
                        )}
                      </td>
                      <td className="px-6 py-4 whitespace-nowrap">
                        {metric ? (
                          <div className="flex items-center gap-2">
                            <Clock className="w-4 h-4 text-muted-foreground" />
                            <span className={`text-sm font-medium ${getResponseTimeColor(metric.responseTime)}`}>
                              {metric.responseTime}ms
                            </span>
                          </div>
                        ) : (
                          <span className="text-sm text-muted-foreground">-</span>
                        )}
                      </td>
                      <td className="px-6 py-4 whitespace-nowrap">
                        {metric ? (
                          <div className="flex items-center gap-2">
                            <Zap className="w-4 h-4 text-muted-foreground" />
                            <span className={`text-sm font-medium ${getUptimeColor(metric.uptime)}`}>
                              {metric.uptime.toFixed(1)}%
                            </span>
                          </div>
                        ) : (
                          <span className="text-sm text-muted-foreground">-</span>
                        )}
                      </td>
                      <td className="px-6 py-4 whitespace-nowrap">
                        {metric ? (
                          <span className="text-sm text-muted-foreground">
                            {metric.lastChecked.toLocaleTimeString()}
                          </span>
                        ) : (
                          <span className="text-sm text-muted-foreground">-</span>
                        )}
                      </td>
                      <td className="px-6 py-4 whitespace-nowrap">
                        {metric ? (
                          <span className={`text-sm font-medium ${metric.consecutiveFailures > 0 ? 'text-destructive' : 'text-muted-foreground'}`}>
                            {metric.consecutiveFailures}
                          </span>
                        ) : (
                          <span className="text-sm text-muted-foreground">-</span>
                        )}
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Average Response Time Chart */}
      {agents.length > 0 && Object.keys(healthMetrics).length > 0 && (
        <div className="bg-card border border-border rounded-lg p-6 shadow-sm">
          <h4 className="text-lg font-semibold text-foreground mb-4">
            Average Response Time: {overallHealth.averageResponseTime}ms
          </h4>
          <div className="space-y-3">
            {agents.map((agent) => {
              const metric = healthMetrics[agent.id];
              if (!metric) return null;

              const maxResponseTime = Math.max(
                ...Object.values(healthMetrics).map(m => m.responseTime),
                1000
              );
              const percentage = (metric.responseTime / maxResponseTime) * 100;

              return (
                <div key={agent.id}>
                  <div className="flex items-center justify-between mb-1">
                    <span className="text-sm font-medium text-foreground">
                      {agent.name}
                    </span>
                    <span className={`text-sm font-semibold ${getResponseTimeColor(metric.responseTime)}`}>
                      {metric.responseTime}ms
                    </span>
                  </div>
                  <div className="w-full bg-muted rounded-full h-2">
                    <div
                      className={`h-2 rounded-full transition-all ${
                        metric.responseTime < 1000
                          ? 'bg-success'
                          : metric.responseTime < 3000
                          ? 'bg-warning'
                          : 'bg-destructive'
                      }`}
                      style={{ width: `${percentage}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}