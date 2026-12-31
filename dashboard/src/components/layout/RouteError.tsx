import { useRouter, type ErrorComponentProps } from '@tanstack/react-router';
import { AlertTriangle, RefreshCw } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Button } from '@/yads/components/Button';

/**
 * A page that failed to load or render. It offers a retry and never shows a
 * stack trace or raw error outside development builds.
 */
export function RouteError({ error, reset }: ErrorComponentProps) {
  const router = useRouter();
  const retry = () => {
    reset();
    void router.invalidate();
  };
  return (
    <main className="flex min-h-96 items-center justify-center p-6">
      <div role="alert" className="flex max-w-md flex-col items-center gap-4 text-center">
        <Icon icon={AlertTriangle} size="x-large" className="text-content-danger" />
        <h1 className="text-2xl font-semibold text-content-emphasized">Something went wrong</h1>
        <p className="text-content-subtle">This page couldn’t be shown. Try again, or reload the page.</p>
        {import.meta.env.DEV && error instanceof Error && (
          <pre className="max-h-40 w-full overflow-auto rounded-button bg-surface-canvas-overlay p-3 text-left text-xs">
            {error.message}
          </pre>
        )}
        <div className="flex gap-2">
          <Button appearance="primary" startIcon={RefreshCw} onClick={retry}>
            Try again
          </Button>
          <Button appearance="secondary" onClick={() => window.location.reload()}>
            Reload page
          </Button>
        </div>
      </div>
    </main>
  );
}
