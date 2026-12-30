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
  };
}
