// dashboard/lib/contexts/FilterContext.tsx
'use client';

import React, { createContext, useContext, useState, useEffect, useCallback, useMemo, useRef } from 'react'; // eslint-disable-line no-restricted-syntax
import { FilterSettings, FilterCondition, defaultFilterSettings } from '../types/filter';
import { useConfig } from './ConfigContext';
import { useMountEffect } from '@/hooks/useMountEffect';
import { isDuplicateCondition, MAP_COUNTRY_CONDITION_ID } from '../utils/filter-utils';

function dedupeConditions(conditions: FilterCondition[]): FilterCondition[] {
  const result: FilterCondition[] = [];
  for (const condition of conditions) {
    if (!result.some((c) => isDuplicateCondition(c, condition))) {
      result.push(condition);
    }
  }
  return result;
}

interface FilterContextType {
  settings: FilterSettings;
  updateSettings: (settings: Partial<FilterSettings>) => void;
  resetSettings: () => void;
  addCustomCondition: (condition: FilterCondition) => void;
  removeCustomCondition: (id: string) => void;
  updateCustomCondition: (id: string, condition: Partial<FilterCondition>) => void;
  /**
   * Shows only one country everywhere (table, charts, map), or clears that
   * choice with null. The map calls it when a country is picked (T18.3).
   */
  selectCountry: (countryCode: string | null) => void;
}

const FilterContext = createContext<FilterContextType | undefined>(undefined);

const STORAGE_KEY = 'traefik-filter-settings';

export function FilterProvider({ children }: { children: React.ReactNode }) {
  const { config, loading: configLoading } = useConfig();
  const [settings, setSettings] = useState<FilterSettings>(defaultFilterSettings);
  const [hydrated, setHydrated] = useState(false);
  const hideInternalTrafficInitializedRef = useRef(false);

  // Load settings from localStorage on mount
  // BEST PRACTICE FIX: Wrap localStorage operations in try-catch for private browsing mode
  useMountEffect(() => {
    try {
      const stored = localStorage.getItem(STORAGE_KEY);
      if (stored) {
        try {
          const parsed = JSON.parse(stored);
          setSettings({ ...defaultFilterSettings, ...parsed });
          hideInternalTrafficInitializedRef.current = typeof parsed.hideInternalTraffic === 'boolean';
        } catch (e) {
          console.error('Failed to parse filter settings:', e);
          // Clear corrupted data
          try {
            localStorage.removeItem(STORAGE_KEY);
          } catch {
            // Ignore removal errors
          }
        }
      }
    } catch (error) {
      // localStorage not available (private browsing, quota exceeded, etc.)
      console.warn('localStorage not available, using default filter settings:', error);
      // Continue with default settings
    } finally {
      setHydrated(true);
    }
  });

  // eslint-disable-next-line no-restricted-syntax
  useEffect(() => {
    if (!hydrated || configLoading || hideInternalTrafficInitializedRef.current) return;

    setSettings((prev) => ({
      ...prev,
      hideInternalTraffic: config.hideInternalTrafficDefault,
    }));
    hideInternalTrafficInitializedRef.current = true;
  }, [config.hideInternalTrafficDefault, configLoading, hydrated]);

  // Save settings to localStorage whenever they change
  // BEST PRACTICE FIX: Wrap localStorage operations in try-catch
  // eslint-disable-next-line no-restricted-syntax
  useEffect(() => {
    if (!hydrated || !hideInternalTrafficInitializedRef.current) return;
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(settings));
    } catch (error) {
      // Handle quota exceeded or private browsing mode
      if (error instanceof DOMException && error.name === 'QuotaExceededError') {
        console.warn('localStorage quota exceeded, cannot save filter settings');
      } else {
        console.warn('Failed to save filter settings to localStorage:', error);
      }
      // Continue without saving - settings will persist in memory for this session
    }
  }, [settings]); // eslint-disable-line react-hooks/exhaustive-deps -- intentionally omits hydrated to avoid saving during hydration

  // PERFORMANCE FIX: Memoize callback functions to prevent unnecessary re-renders
  const updateSettings = useCallback((newSettings: Partial<FilterSettings>) => {
    setSettings((prev) => {
      // If new settings explicitly provide arrays, use them directly (for removals)
      // Otherwise, merge arrays (for additions)
      const mergedExcludedIPs = newSettings.excludedIPs !== undefined
        ? newSettings.excludedIPs
        : prev.excludedIPs;

      const mergedExcludePaths = newSettings.excludePaths !== undefined
        ? newSettings.excludePaths
        : prev.excludePaths;

      const mergedStatusCodes = newSettings.excludeStatusCodes !== undefined
        ? newSettings.excludeStatusCodes
        : prev.excludeStatusCodes;

      const mergedProxySettings = newSettings.proxySettings
        ? {
            ...prev.proxySettings,
            ...newSettings.proxySettings,
            customHeaders: newSettings.proxySettings.customHeaders !== undefined
              ? newSettings.proxySettings.customHeaders
              : prev.proxySettings.customHeaders,
          }
        : prev.proxySettings;

      const mergedCustomConditions = newSettings.customConditions !== undefined
        ? newSettings.customConditions
        : prev.customConditions;

      const mergedInternalIPRanges = newSettings.internalIPRanges !== undefined
        ? newSettings.internalIPRanges
        : prev.internalIPRanges;

      return {
        ...prev,
        ...newSettings,
        excludedIPs: mergedExcludedIPs,
        excludePaths: mergedExcludePaths,
        excludeStatusCodes: mergedStatusCodes,
        proxySettings: mergedProxySettings,
        customConditions: mergedCustomConditions,
        internalIPRanges: mergedInternalIPRanges,
      };
    });
  }, []);

  const resetSettings = useCallback(() => {
    setSettings({
      ...defaultFilterSettings,
      hideInternalTraffic: config.hideInternalTrafficDefault,
    });
    hideInternalTrafficInitializedRef.current = true;
    // BEST PRACTICE FIX: Wrap localStorage operations in try-catch
    try {
      localStorage.removeItem(STORAGE_KEY);
    } catch (error) {
      console.warn('Failed to remove filter settings from localStorage:', error);
      // Continue - settings are reset in state anyway
    }
  }, [config.hideInternalTrafficDefault]);

  const addCustomCondition = useCallback((condition: FilterCondition) => {
    setSettings((prev) => {
      if (prev.customConditions.some((existing) => isDuplicateCondition(existing, condition))) {
        return prev;
      }

      return {
        ...prev,
        customConditions: [...prev.customConditions, condition],
      };
    });
  }, []);

  const removeCustomCondition = useCallback((id: string) => {
    setSettings((prev) => ({
      ...prev,
      customConditions: prev.customConditions.filter((c) => c.id !== id),
    }));
  }, []);

  const updateCustomCondition = useCallback((id: string, updates: Partial<FilterCondition>) => {
    setSettings((prev) => {
      const updated = prev.customConditions.map((c) =>
        c.id === id ? { ...c, ...updates } : c
      );

      return {
        ...prev,
        customConditions: dedupeConditions(updated),
      };
    });
  }, []);

  const selectCountry = useCallback((countryCode: string | null) => {
    setSettings((prev) => {
      const others = prev.customConditions.filter((c) => c.id !== MAP_COUNTRY_CONDITION_ID);
      const code = countryCode?.trim().toUpperCase() ?? '';
      if (!/^[A-Z]{2}$/.test(code)) return { ...prev, customConditions: others };
      const picked: FilterCondition = {
        id: MAP_COUNTRY_CONDITION_ID,
        name: `Country ${code}`,
        enabled: true,
        type: 'country',
        field: 'country',
        operator: 'equals',
        value: code,
        mode: 'include',
      };
      return { ...prev, customConditions: [...others, picked] };
    });
  }, []);

  // PERFORMANCE FIX: Memoize context value to prevent unnecessary re-renders
  const contextValue = useMemo(
    () => ({
      settings,
      updateSettings,
      resetSettings,
      addCustomCondition,
      removeCustomCondition,
      updateCustomCondition,
      selectCountry,
    }),
    [settings, updateSettings, resetSettings, addCustomCondition, removeCustomCondition, updateCustomCondition, selectCountry]
  );

  return (
    <FilterContext.Provider value={contextValue}>
      {children}
    </FilterContext.Provider>
  );
}

export function useFilters() {
  const context = useContext(FilterContext);
  if (context === undefined) {
    throw new Error('useFilters must be used within a FilterProvider');
  }
  return context;
}
