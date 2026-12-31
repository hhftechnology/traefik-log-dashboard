// The Chart | Table switch every breakdown chart and meter list carries, so
// the same figures can always be read as a table. The time-series chart has
// its own in its block header; this one sits above a chart inside a card.
import { SegmentedControl } from '@/yads/components/SegmentedControl';

export type ChartView = 'chart' | 'table';

export interface ViewSwitchProps {
  /** What the chart shows, short: the switch is named "<label> view". */
  label: string;
  value: ChartView;
  onChange: (view: ChartView) => void;
}

export default function ViewSwitch({ label, value, onChange }: ViewSwitchProps) {
  return (
    <SegmentedControl
      aria-label={`${label} view`}
      size="small"
      value={value}
      onValueChange={(next) => onChange(next === 'table' ? 'table' : 'chart')}
    >
      <SegmentedControl.Item value="chart">Chart</SegmentedControl.Item>
      <SegmentedControl.Item value="table">Table</SegmentedControl.Item>
    </SegmentedControl>
  );
}
