// Formatting shared by the geography drill-down cards (T27.6, T27.7): a
// count the server does not have shows as a dash, never 0.
import { formatFullNumber } from '@/yads/components/Chart';

export const NONE = '—';
export const count = (v: number | null | undefined) => (v == null ? NONE : formatFullNumber(v));
export const share = (v: number | null, total: number | null | undefined) =>
  v === null || total == null || total <= 0 ? NONE : `${((v / total) * 100).toFixed(1)}%`;

export function collectionNote(c: { approximate: boolean; collectedSince: string | null } | undefined, from: string | undefined): string | null {
  if (!c) return null;
  if (c.collectedSince === null) return 'Not collected for this range: the breakdown starts when it is turned on.';
  const parts: string[] = [];
  if (from && Date.parse(c.collectedSince) > Date.parse(from)) {
    parts.push(`Collected since ${new Date(c.collectedSince).toLocaleString()}; earlier requests are not broken down.`);
  }
  if (c.approximate) parts.push('Small entries may count low over this range: long lists keep their largest entries.');
  return parts.length ? parts.join(' ') : null;
}
