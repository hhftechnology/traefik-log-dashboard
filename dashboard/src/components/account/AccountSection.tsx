import type { ReactNode } from 'react';
import { Card } from '@/yads/components/Card';

/** One block of the account page: a heading, a line of help and its content. */
export function AccountSection({
  id,
  title,
  description,
  action,
  children,
}: {
  id: string;
  title: string;
  description?: ReactNode;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section aria-labelledby={`${id}-title`}>
      <Card padding={4}>
        <div className="flex flex-col gap-4">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex flex-col gap-1">
              <h2 id={`${id}-title`} className="text-lg font-semibold text-content-emphasized">
                {title}
              </h2>
              {description && <p className="text-sm text-content-subtle">{description}</p>}
            </div>
            {action}
          </div>
          {children}
        </div>
      </Card>
    </section>
  );
}
