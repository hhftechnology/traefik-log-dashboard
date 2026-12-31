// What each dashboard tab shows while it loads: YADS skeletons in the shape
// of the cards that replace them, in the same grid, so nothing jumps when
// the figures land. The skeletons say nothing to a screen reader; the region
// around them is busy and says what is loading.
import { Card, CardContent, CardHeader } from '@/components/layout/SectionCard';
import { GLOBE_HEIGHT } from '@/components/maps/globe-size';
import { Skeleton } from '@/yads/components/Skeleton';
import type { DashboardTab } from '@/utils/explore';

/** Real lines are not all the same length, and neither are these. */
const LINES = ['w-full', 'w-4/5', 'w-11/12', 'w-3/5', 'w-2/3'];

function Figure() {
  return (
    <Card>
      <CardContent className="p-4">
        <Skeleton.Text size="base" className="w-2/5" />
        <Skeleton.Text size="xl" className="w-1/2" />
        <Skeleton.Text size="sm" appearance="subtle" className="w-3/5" />
      </CardContent>
    </Card>
  );
}

function Title() {
  return (
    <CardHeader className="pb-2">
      <Skeleton.Text className="w-1/3" />
    </CardHeader>
  );
}

/** A card with a title and rows, such as a ranking or a table. */
function Rows({ rows = LINES.length }: { rows?: number }) {
  return (
    <Card>
      <Title />
      <CardContent className="flex flex-col gap-2">
        {Array.from({ length: rows }, (_, i) => (
          <Skeleton.Text key={i} appearance={i % 2 ? 'subtle' : 'default'} className={LINES[i % LINES.length]} />
        ))}
      </CardContent>
    </Card>
  );
}

function Picture({ className }: { className: string }) {
  return (
    <Card>
      <Title />
      <CardContent>
        <Skeleton appearance="subtle" className={`w-full rounded-lg ${className}`} />
      </CardContent>
    </Card>
  );
}

const times = (n: number, draw: (i: number) => React.ReactNode) => Array.from({ length: n }, (_, i) => draw(i));

function shape(tab: DashboardTab) {
  switch (tab) {
    case 'overview':
      return (
        <>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-5">{times(5, (i) => <Figure key={i} />)}</div>
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
            <div className="lg:col-span-2">
              <Picture className="h-72" />
            </div>
            <Rows />
          </div>
        </>
      );
    case 'traffic':
      return (
        <>
          <Picture className="h-6" />
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">{times(4, (i) => <Rows key={i} />)}</div>
        </>
      );
    case 'clients':
      return (
        <>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">{times(2, (i) => <Figure key={i} />)}</div>
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">{times(2, (i) => <Rows key={i} />)}</div>
        </>
      );
    case 'geography':
      return (
        <>
          <Rows />
          <Picture className={GLOBE_HEIGHT} />
        </>
      );
    case 'system':
      return <div className="grid grid-cols-1 gap-4 md:grid-cols-3">{times(3, (i) => <Figure key={i} />)}</div>;
    case 'logs':
      return (
        <>
          <Rows rows={3} />
          <Rows rows={10} />
        </>
      );
  }
}

/** The figures of a tab, under its own heading. */
export function FiguresSkeleton({ tab, label = 'Loading…' }: { tab: DashboardTab; label?: string }) {
  return (
    <div role="status" aria-busy="true" className="flex flex-col gap-4" data-testid="section-skeleton">
      <span className="sr-only">{label}</span>
      {shape(tab)}
    </div>
  );
}

/** A whole tab, heading and range control included, while its code loads. */
export function SectionSkeleton({ tab }: { tab: DashboardTab }) {
  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between gap-4">
        <Skeleton.Text className="w-24" />
        {tab !== 'system' && tab !== 'logs' && <Skeleton className="h-8 w-60 rounded-input" />}
      </div>
      <FiguresSkeleton tab={tab} />
    </div>
  );
}
