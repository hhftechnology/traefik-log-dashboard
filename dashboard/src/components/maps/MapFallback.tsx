// The static world view the geography card shows when the interactive map
// cannot draw: no WebGL2, the basemap's style or tiles failed, the browser
// is offline, or the administrator turned the basemap off. It draws the
// same placed countries on a built-in land outline (Natural Earth), loads
// nothing, and says why. The table above it carries the same counts and
// is the keyboard path, so this picture is hidden from screen readers
// except for its title.
import { memo, type ReactNode } from 'react';
import { Banner } from '@/yads/components/Banner';
import { countryName } from '@/utils/geography';
import { equirectangular, markerRadius, type PlacedCountry } from '@/utils/geo-features';
import { WORLD_LAND_PATH } from './world-land';

export type FallbackReason = 'webgl' | 'style' | 'tiles' | 'offline' | 'disabled';

const MESSAGES: Record<Exclude<FallbackReason, 'disabled'>, { title: string; text: string }> = {
  webgl: {
    title: 'Interactive map unavailable in this browser',
    text: 'The map needs WebGL2, which this browser or device does not offer. The table has every count.',
  },
  style: {
    title: 'The map style could not be loaded',
    text: 'The basemap provider did not answer or sent a style the map cannot read. The table has every count.',
  },
  tiles: {
    title: 'The map tiles could not be loaded',
    text: 'The basemap provider did not send map tiles in time. The table has every count.',
  },
  offline: {
    title: 'The browser is offline',
    text: 'The basemap needs a network connection. The table has every count.',
  },
};

export interface MapFallbackProps {
  placed: readonly PlacedCountry[];
  reason: FallbackReason;
  selected: string | null;
  /** A retry button or similar, shown in the banner. */
  action?: ReactNode;
  /** A place's name; countryName by default. */
  nameOf?: (code: string) => string;
}

function MapFallback({ placed, reason, selected, action, nameOf = countryName }: MapFallbackProps) {
  const max = placed.reduce((m, c) => Math.max(m, c.requests), 0);
  const message = reason === 'disabled' ? null : MESSAGES[reason];
  return (
    <div className="space-y-3" data-testid="map-fallback" data-reason={reason}>
      {message ? (
        <Banner type="warning" title={message.title} action={action}>
          {message.text}
        </Banner>
      ) : (
        <p className="text-xs text-content-subtle">The basemap is turned off, so this outline is drawn without one.</p>
      )}
      <svg
        viewBox="0 0 360 180"
        className="h-auto w-full rounded-lg border bg-surface-background-subtle"
        role="img"
        aria-label="World outline with a dot for each country that sent requests"
        data-testid="static-map"
      >
        <path d={WORLD_LAND_PATH} className="fill-surface-background-emphasized" stroke="none" />
        {placed.map((c) => {
          const [x, y] = equirectangular(c.lng, c.lat);
          const r = markerRadius(c.requests, max);
          return (
            <circle
              key={c.code}
              cx={x}
              cy={y}
              r={r}
              data-code={c.code}
              data-requests={c.requests}
              fill="var(--data-viz-categorical-01)"
              fillOpacity={0.85}
              stroke={c.code === selected ? 'var(--content-primary)' : 'var(--surface-canvas)'}
              strokeWidth={c.code === selected ? 1.2 : 0.5}
            >
              <title>{`${nameOf(c.code)}: ${c.requests.toLocaleString('en')} requests`}</title>
            </circle>
          );
        })}
      </svg>
    </div>
  );
}

export default memo(MapFallback);
