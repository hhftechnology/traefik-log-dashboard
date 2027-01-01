// The dashboard's tab, time range and drill-down trail, read from and written
// to the URL (utils/explore.ts). Each step is a history entry, so the
// browser's Back button climbs the trail one level at a time.
import { useCallback, useMemo } from 'react';
import { useNavigate, useSearch } from '@tanstack/react-router';
import type { SummaryRange } from '@/hooks/useSummaries';
import {
  parseDashboardSearch,
  searchFilters,
  searchRange,
  withExplore,
  withRange,
  type DashboardSearch,
  type DashboardTab,
  type ExploreFilters,
} from '@/utils/explore';

export interface DashboardView {
  tab: DashboardTab;
  range: SummaryRange;
  exploring: boolean;
  filters: ExploreFilters;
  setTab: (tab: DashboardTab) => void;
  setRange: (range: SummaryRange) => void;
  /** Opens the explorer on these filters, and on another range if given, or closes it for null. */
  explore: (filters: ExploreFilters | null, range?: SummaryRange) => void;
  /** The geography drill-down's place key (DE/BY/Munich) and where-from subject (T27.7). */
  geo: string | null;
  setGeo: (key: string | null) => void;
  reach: { by: 'service' | 'router'; name: string } | null;
  /** Shows where a service or router is reached from, on the Geography tab; null closes it. */
  setReach: (reach: { by: 'service' | 'router'; name: string } | null) => void;
}

export function useDashboardView(): DashboardView {
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  const search = useMemo(() => parseDashboardSearch(raw), [raw]);

  const update = useCallback(
    (change: (current: DashboardSearch) => DashboardSearch) => {
      void navigate({ to: '.', search: (current: Record<string, unknown>) => change(parseDashboardSearch(current)), resetScroll: false });
    },
    [navigate],
  );

  return {
    tab: search.tab ?? 'overview',
    range: useMemo(() => searchRange(search), [search]),
    exploring: search.explore === true,
    filters: useMemo(() => searchFilters(search), [search]),
    setTab: useCallback((tab) => update((current) => parseDashboardSearch({ ...current, tab })), [update]),
    setRange: useCallback((range) => update((current) => withRange(current, range)), [update]),
    explore: useCallback((filters, range) => update((current) => withExplore(range ? withRange(current, range) : current, filters)), [update]),
    geo: search.geo ?? null,
    setGeo: useCallback((key) => update((current) => parseDashboardSearch({ ...current, geo: key ?? undefined })), [update]),
    reach: useMemo(() => {
      if (!search.reach) return null;
      const at = search.reach.indexOf(':');
      return { by: search.reach.slice(0, at) as 'service' | 'router', name: search.reach.slice(at + 1) };
    }, [search.reach]),
    setReach: useCallback(
      (reach) =>
        update((current) =>
          parseDashboardSearch({ ...current, tab: reach ? 'geography' : current.tab, reach: reach ? `${reach.by}:${reach.name}` : undefined }),
        ),
      [update],
    ),
  };
}
