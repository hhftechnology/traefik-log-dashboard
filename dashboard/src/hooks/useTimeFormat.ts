import { useSyncExternalStore } from 'react';
import { formatDateTime, formatRange, formatTime, type TimeFormatOptions, type TimeInput } from '@/utils/time-format';
import { hourCycleFor, preferencesStore, type TimeFormatChoice } from '@/utils/stores/preferences-store';
import { sessionStore } from '@/utils/stores/session-store';
import { useSession } from './useSession';

/** The signed-in user's time format, for code outside React. */
export function currentTimeFormat(): TimeFormatOptions {
  const userId = sessionStore().getSnapshot().user?.id;
  return { hourCycle: hourCycleFor(preferencesStore().getTimeFormat(userId)) };
}

export interface UseTimeFormat {
  choice: TimeFormatChoice;
  setChoice: (choice: TimeFormatChoice) => void;
  formatTime: (value: TimeInput, options?: TimeFormatOptions) => string;
  formatDateTime: (value: TimeInput, options?: TimeFormatOptions) => string;
  formatRange: (start: TimeInput, end: TimeInput, options?: TimeFormatOptions) => string;
}

/**
 * Formatters bound to the signed-in user's 12- or 24-hour choice. A component
 * that uses this re-renders when the choice changes, in this tab or another.
 */
export function useTimeFormat(): UseTimeFormat {
  const store = preferencesStore();
  useSyncExternalStore(store.subscribe, store.getVersion, store.getVersion);
  const userId = useSession().user?.id;
  const choice = store.getTimeFormat(userId);
  const base: TimeFormatOptions = { hourCycle: hourCycleFor(choice) };
  return {
    choice,
    setChoice: (next) => {
      if (userId) store.setTimeFormat(userId, next);
    },
    formatTime: (value, options) => formatTime(value, { ...base, ...options }),
    formatDateTime: (value, options) => formatDateTime(value, { ...base, ...options }),
    formatRange: (start, end, options) => formatRange(start, end, { ...base, ...options }),
  };
}
