import { useState } from 'react';
import { RefreshCw, ServerOff } from 'lucide-react';
import { Button } from '@/yads/components/Button';
import { useSession } from '@/hooks/useSession';
import { sessionStore } from '@/utils/stores/session-store';
import { errorText } from '@/api/client';

/** Shown while the session is read, and when the server cannot be reached. */
export function SessionUnavailable() {
  const { status, error } = useSession();
  const [retrying, setRetrying] = useState(false);
  if (status === 'unknown') {
    return (
      <div className="flex min-h-[60vh] items-center justify-center" role="status" aria-live="polite">
        <span className="text-content-subtle">Loading…</span>
      </div>
    );
  }
  const retry = async () => {
    setRetrying(true);
    try {
      await sessionStore().load();
    } finally {
      setRetrying(false);
    }
  };
  return (
    <main className="flex min-h-[60vh] items-center justify-center p-6">
      <div className="flex max-w-md flex-col items-center gap-4 text-center">
        <ServerOff className="size-10 text-content-subtle" aria-hidden />
        <h1 className="text-2xl font-semibold text-content-emphasized">Can’t reach the dashboard server</h1>
        <p className="text-content-subtle">{errorText(error)}</p>
        <Button appearance="primary" startIcon={RefreshCw} onClick={retry} disabled={retrying}>
          Try again
        </Button>
      </div>
    </main>
  );
}
