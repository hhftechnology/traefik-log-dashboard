import { currentTimeFormat } from '@/hooks/useTimeFormat';
import { formatDateTime } from '@/utils/time-format';

/** A date and time in the signed-in user's 12- or 24-hour format. */
export function formatWhen(iso: string | null | undefined): string {
  if (!iso) return 'Never';
  return formatDateTime(iso, currentTimeFormat());
}
