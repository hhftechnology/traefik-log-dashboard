import { Link } from '@tanstack/react-router';
import { Compass } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Button } from '@/yads/components/Button';

export default function NotFoundPage() {
  return (
    <main className="flex min-h-96 items-center justify-center p-6">
      <div className="flex max-w-md flex-col items-center gap-4 text-center">
        <Icon icon={Compass} size="x-large" className="text-content-subtle" />
        <h1 className="text-2xl font-semibold text-content-emphasized">Page not found</h1>
        <p className="text-content-subtle">The page you’re looking for doesn’t exist or has moved.</p>
        <Button appearance="primary" render={<Link to="/dashboard" />}>
          Go to the dashboard
        </Button>
      </div>
    </main>
  );
}
