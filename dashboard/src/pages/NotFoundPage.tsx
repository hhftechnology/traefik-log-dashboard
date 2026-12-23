import { Link } from '@tanstack/react-router';
import { Compass } from 'lucide-react';
import { Button } from '@/yads/components/Button';

export default function NotFoundPage() {
  return (
    <main className="flex min-h-[60vh] items-center justify-center p-6">
      <div className="flex max-w-md flex-col items-center gap-4 text-center">
        <Compass className="size-10 text-content-subtle" aria-hidden />
        <h1 className="text-2xl font-semibold text-content-emphasized">Page Not Found</h1>
        <p className="text-content-subtle">The page you’re looking for doesn’t exist or has moved.</p>
        <Button appearance="primary" render={<Link to="/dashboard" />}>
          Go to the dashboard
        </Button>
      </div>
    </main>
  );
}
