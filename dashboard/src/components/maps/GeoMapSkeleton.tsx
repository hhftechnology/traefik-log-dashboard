import { cn } from '@/yads/lib/cn';
import { GLOBE_HEIGHT } from './globe-size';
import { Skeleton } from '@/yads/components/Skeleton';

/** The globe and its row of places, while the map's code is on its way. */
export function GeoMapSkeleton() {
  return (
    <div className="flex flex-col gap-3" aria-busy="true">
      <span className="sr-only">Loading the map…</span>
      <Skeleton className={cn('w-full rounded-lg', GLOBE_HEIGHT)} />
      <div className="flex flex-wrap gap-2">
        {['w-20', 'w-32', 'w-28', 'w-36'].map((width) => (
          <Skeleton key={width} className={`h-8 rounded-button ${width}`} />
        ))}
      </div>
    </div>
  );
}
