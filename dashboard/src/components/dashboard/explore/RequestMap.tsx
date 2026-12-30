// Every loaded request as one mark: when it arrived against how long it took,
// so a slow spell or a burst of errors shows before any row is read. A click
// opens the nearest request in the list below.
//
// The list holds the same requests and works from the keyboard, so the map is
// hidden from assistive technology instead of adding hundreds of stops.
import { memo, useMemo, type MouseEvent } from 'react';
import type { AccessLogRecord } from '@/utils/explore';

const WIDTH = 640;
const HEIGHT = 96;
const PAD = 8;

interface Mark {
  id: string;
  x: number;
  y: number;
  status: number;
}

function place(records: AccessLogRecord[]): Mark[] {
  const known = records.filter((r) => r.durationMs !== null && !Number.isNaN(Date.parse(r.time)));
  const times = known.map((r) => Date.parse(r.time));
  const start = times.reduce((a, b) => Math.min(a, b), Infinity);
  const span = times.reduce((a, b) => Math.max(a, b), -Infinity) - start || 1;
  // A log scale, so one request of 30 s doesn't flatten the rest.
  const heights = known.map((r) => Math.log10(1 + (r.durationMs ?? 0)));
  const top = heights.reduce((a, b) => Math.max(a, b), 0) || 1;
  return known.map((r, i) => ({
    id: r.id,
    x: PAD + ((times[i] - start) / span) * (WIDTH - 2 * PAD),
    y: HEIGHT - PAD - (heights[i] / top) * (HEIGHT - 2 * PAD),
    status: r.status ?? 0,
  }));
}

interface RequestMapProps {
  records: AccessLogRecord[];
  selectedId: string | null;
  onSelect: (id: string) => void;
}

function RequestMap({ records, selectedId, onSelect }: RequestMapProps) {
  const marks = useMemo(() => place(records), [records]);
  if (marks.length < 2) return null;

  function selectNearest(event: MouseEvent<SVGSVGElement>) {
    const box = event.currentTarget.getBoundingClientRect();
    const x = event.clientX - box.left;
    const y = event.clientY - box.top;
    let nearest = marks[0];
    let best = Infinity;
    for (const mark of marks) {
      const distance = ((mark.x / WIDTH) * box.width - x) ** 2 + ((mark.y / HEIGHT) * box.height - y) ** 2;
      if (distance < best) {
        best = distance;
        nearest = mark;
      }
    }
    onSelect(nearest.id);
  }

  return (
    <figure aria-hidden data-testid="request-map">
      <svg
        viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
        preserveAspectRatio="none"
        className="h-24 w-full cursor-pointer rounded-container-inner bg-surface-background-subtle"
        onClick={selectNearest}
      >
        {marks.map((mark) => {
          const failed = mark.status >= 500;
          const color = failed
            ? 'stroke-data-viz-sentiment-negative'
            : mark.status >= 400
              ? 'stroke-data-viz-categorical-02'
              : 'stroke-data-viz-categorical-06';
          // A line of no length with a round or square cap stays a dot at any
          // width: the stroke doesn't stretch with the box.
          return (
            <line
              key={mark.id}
              x1={mark.x}
              x2={mark.x}
              y1={mark.y}
              y2={mark.y}
              vectorEffect="non-scaling-stroke"
              strokeLinecap={failed ? 'square' : 'round'}
              strokeWidth={mark.id === selectedId ? 12 : 6}
              strokeOpacity={mark.id === selectedId ? 1 : 0.7}
              className={color}
            />
          );
        })}
      </svg>
      <figcaption className="mt-1 flex flex-wrap justify-between gap-x-4 text-sm text-content-subtle">
        <span>Older to newer; higher is slower</span>
        <span className="flex gap-3">
          <span className="flex items-center gap-1.5">
            <span className="size-2 rounded-full bg-data-viz-categorical-02" />
            4xx
          </span>
          <span className="flex items-center gap-1.5">
            <span className="size-2 bg-data-viz-sentiment-negative" />
            5xx
          </span>
        </span>
      </figcaption>
    </figure>
  );
}

export default memo(RequestMap);
