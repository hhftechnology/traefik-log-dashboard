// What the overview and traffic sections show in place of figures while the
// server's summaries are loading, refused or failing.
import { AlertTriangle, Lock } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { FiguresSkeleton } from './SectionSkeleton';
import type { DashboardTab } from '@/utils/explore';
import { Button } from '@/yads/components/Button';
import { ApiError, errorText } from '@/api/client';

export function isDenied(error: unknown): boolean {
  return error instanceof ApiError && error.status === 403;
}

export interface SummaryStatusProps {
  /** The tab that is loading: its skeleton has the shape of its cards. */
  tab: DashboardTab;
  loading: boolean;
  error: unknown;
  onRetry: () => void;
}

export default function SummaryStatus({ tab, loading, error, onRetry }: SummaryStatusProps) {
  if (isDenied(error)) {
    return (
      <div role="status" className="flex flex-col items-center gap-2 rounded-container-inner border bg-surface-background-primary py-12 text-center text-content-subtle">
        <Icon icon={Lock} size="x-large" />
        <p className="text-sm font-semibold text-content-primary">You don’t have permission to see these metrics.</p>
        <p className="text-xs">Ask an administrator for access to this agent.</p>
      </div>
    );
  }
  if (error) {
    return (
      <div role="alert" className="flex flex-col items-center gap-3 rounded-container-inner border bg-surface-background-primary py-12 text-center">
        <Icon icon={AlertTriangle} size="x-large" className="text-content-danger" />
        <p className="text-sm font-semibold">Couldn’t load the summaries</p>
        <p className="text-xs text-content-subtle">{errorText(error)}</p>
        <Button size="small" appearance="secondary" onClick={onRetry}>
          Try again
        </Button>
      </div>
    );
  }
  return <FiguresSkeleton tab={tab} label={loading ? 'Loading summaries…' : 'Waiting for summaries…'} />;
}
