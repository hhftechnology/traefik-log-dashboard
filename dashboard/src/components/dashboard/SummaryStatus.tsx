// What the overview and traffic sections show in place of figures while the
// server's summaries are loading, refused or failing.
import { AlertTriangle, Loader2, Lock } from 'lucide-react';
import { Button } from '@/yads/components/Button';
import { ApiError, errorText } from '@/api/client';

export function isDenied(error: unknown): boolean {
  return error instanceof ApiError && error.status === 403;
}

export interface SummaryStatusProps {
  loading: boolean;
  error: unknown;
  onRetry: () => void;
}

export default function SummaryStatus({ loading, error, onRetry }: SummaryStatusProps) {
  if (isDenied(error)) {
    return (
      <div role="status" className="flex flex-col items-center gap-2 rounded-lg border bg-surface-background-primary py-12 text-center text-content-subtle">
        <Lock className="h-6 w-6" aria-hidden />
        <p className="text-sm font-medium text-content-primary">You don’t have permission to see these metrics.</p>
        <p className="text-xs">Ask an administrator for access to this agent.</p>
      </div>
    );
  }
  if (error) {
    return (
      <div role="alert" className="flex flex-col items-center gap-3 rounded-lg border bg-surface-background-primary py-12 text-center">
        <AlertTriangle className="h-6 w-6 text-content-danger" aria-hidden />
        <p className="text-sm font-medium">Couldn’t load the summaries</p>
        <p className="text-xs text-content-subtle">{errorText(error)}</p>
        <Button size="small" appearance="secondary" onClick={onRetry}>
          Try again
        </Button>
      </div>
    );
  }
  return (
    <div role="status" aria-busy={loading} className="flex items-center justify-center gap-2 rounded-lg border bg-surface-background-primary py-12 text-sm text-content-subtle">
      <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" aria-hidden />
      Loading summaries…
    </div>
  );
}
