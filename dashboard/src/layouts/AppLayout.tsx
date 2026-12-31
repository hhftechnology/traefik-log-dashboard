import React from 'react';
import Providers from '@/components/providers/Providers';
import { useSession } from '@/hooks/useSession';

export function AppLayout({ children }: { children: React.ReactNode }) {
  // Keyed by the signed-in user: a sign-out or account change remounts every
  // context, so no state from the previous user survives in React either.
  const { user } = useSession();
  return (
    <Providers key={user?.id ?? 'signed-out'}>
      <div className="min-h-screen bg-surface-canvas">
        {children}
      </div>
    </Providers>
  );
}
