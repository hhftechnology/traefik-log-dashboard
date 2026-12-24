// A sparkline on the YADS Spark: no axes, no tooltip, no animation. A null
// value is a gap in the line, never a drop to zero. Fewer than two values
// draw nothing, since a single point shows no trend. Decorative unless given
// a label: the figure beside it already carries the number.
import { memo, useMemo } from 'react';
import { Spark } from '@/yads/components/Spark';
import { categorical } from '@/yads/components/Chart';

interface SparklineProps {
  data: readonly (number | null)[];
  /** A chart color token; the first categorical color when omitted. */
  color?: string;
  height?: number;
  /** Accessible name; leave it out when the sparkline repeats a figure shown as text. */
  label?: string;
}

function Sparkline({ data, color = categorical(0), height = 50, label }: SparklineProps) {
  const rows = useMemo(() => data.map((value, index) => ({ index, value })), [data]);
  if (data.filter((value) => value !== null).length < 2) return null;
  return label ? (
    <Spark data={rows} dataKey="value" type="line" color={color} height={height} label={label} />
  ) : (
    <Spark data={rows} dataKey="value" type="line" color={color} height={height} decorative />
  );
}

export default memo(Sparkline);
