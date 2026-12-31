import { useEffect, useState } from 'react'; // eslint-disable-line no-restricted-syntax
import { SectionSkeleton } from '@/components/dashboard/SectionSkeleton';
import DashboardWithFilters from '@/components/dashboard/DashboardWithFilters';
import { DashboardShell } from '@/components/layout/DashboardShell';
import { generateTimeSeriesLogs } from '@/utils/demo';
import { TraefikLog } from '@/utils/types';
import { ErrorBoundary } from '@/components/ErrorBoundary';
import { Badge } from '@/yads/components/Badge';
import { useConfig } from '@/utils/contexts/ConfigContext';

export default function DemoDashboardClient() {
  const { config } = useConfig();
  const [logs, setLogs] = useState<TraefikLog[]>([]);
  const [loading, setLoading] = useState(true);
  const [lastUpdate, setLastUpdate] = useState<Date>(new Date());

  // eslint-disable-next-line no-restricted-syntax -- demo data generation with interval
  useEffect(() => {
    const initialLogs = generateTimeSeriesLogs(60, 10);
    setLogs(initialLogs);
    setLoading(false);

    const interval = setInterval(() => {
      setLogs(prevLogs => {
        const newLogs = generateTimeSeriesLogs(1, 10);
        const updatedLogs = [...newLogs, ...prevLogs].slice(0, config.maxLogsDisplay);
        setLastUpdate(new Date());
        return updatedLogs;
      });
    }, config.refreshIntervalMs);

    return () => clearInterval(interval);
  }, [config.maxLogsDisplay, config.refreshIntervalMs]);

  if (loading) {
    return (
      <DashboardShell title="Demo mode" showControls={false}>
        <SectionSkeleton tab="overview" />
      </DashboardShell>
    );
  }

  return (
    <DashboardShell
      title="Demo mode"
      connected={true}
      lastUpdate={lastUpdate}
      logsCount={logs.length}
      showControls={true}
      agentName="Demo Agent"
    >
      <div className="mb-4">
        <Badge color="amber">Demo mode · simulated data</Badge>
      </div>
      <ErrorBoundary>
        <DashboardWithFilters logs={logs} demoMode={true} />
      </ErrorBoundary>
    </DashboardShell>
  );
}
