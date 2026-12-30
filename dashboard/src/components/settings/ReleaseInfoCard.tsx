// Placeholder so the T23.3 state tests compile and run before the card exists
// (reproduce first). Replaced by the card in the next commit.
import type { ReleaseStatus } from '@/api/releases';

export interface ReleaseInfoCardProps {
  canRefresh: boolean;
  load?: (signal: AbortSignal) => Promise<ReleaseStatus>;
  refresh?: () => Promise<ReleaseStatus>;
  now?: () => number;
}

export function ReleaseInfoCard(props: ReleaseInfoCardProps) {
  void props;
  return null;
}
