// The range control picks a preset or a custom range (#187) and shows what
// the server covered: from-to, granularity, bytes sent (#19) and whether the
// range is complete.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { DEFAULT_RANGE } from '@/hooks/useSummaries';
import TimeRangeControl, { formatRangeEnd } from './TimeRangeControl';

const interval = { from: '2026-01-02T00:00:00.000Z', to: '2026-01-02T01:00:00.000Z', complete: true, granularity: 'minute' as const };

describe('TimeRangeControl', () => {
  it('shows the presets and the covered range with bytes sent', async () => {
    const screen = await render(<TimeRangeControl value={DEFAULT_RANGE} onChange={vi.fn()} interval={interval} sizeBytes={73_400_320} />);
    await expect.element(screen.getByRole('radio', { name: '1 hour' })).toHaveAttribute('aria-checked', 'true');
    const line = screen.getByText(/from minute summaries/);
    await expect.element(line).toHaveTextContent(`${formatRangeEnd(interval.from)} to ${formatRangeEnd(interval.to)}`);
    await expect.element(line).toHaveTextContent('70 MB sent');
  });

  it('says when it is still reading and when bytes are unknown', async () => {
    const reading = await render(<TimeRangeControl value={DEFAULT_RANGE} onChange={vi.fn()} interval={null} />);
    await expect.element(reading.getByText('Reading the selected range…')).toBeVisible();
    await reading.unmount();
    const unknown = await render(<TimeRangeControl value={DEFAULT_RANGE} onChange={vi.fn()} interval={interval} sizeBytes={null} />);
    await expect.element(unknown.getByText(/bytes sent unknown/)).toBeVisible();
  });

  it('marks an incomplete range', async () => {
    const screen = await render(<TimeRangeControl value={DEFAULT_RANGE} onChange={vi.fn()} interval={{ ...interval, complete: false }} />);
    await expect.element(screen.getByText('Incomplete', { exact: true })).toBeVisible();
  });

  it('picks a preset from the keyboard', async () => {
    const onChange = vi.fn();
    const screen = await render(<TimeRangeControl value={DEFAULT_RANGE} onChange={onChange} interval={interval} />);
    (screen.getByRole('radio', { name: '1 hour' }).element() as HTMLElement).focus();
    await userEvent.keyboard('{ArrowRight}');
    expect(onChange).toHaveBeenLastCalledWith({ kind: 'preset', preset: '24h' });
  });

  it('applies a valid custom range and refuses a reversed one', async () => {
    const onChange = vi.fn();
    const now = () => new Date('2026-01-03T12:00:00.000Z');
    const screen = await render(<TimeRangeControl value={DEFAULT_RANGE} onChange={onChange} interval={interval} now={now} />);
    await userEvent.click(screen.getByRole('radio', { name: 'Custom' }));
    const from = screen.getByLabelText('From');
    const to = screen.getByLabelText('To');

    await userEvent.fill(from, '2026-01-02T10:00');
    await userEvent.fill(to, '2026-01-02T09:00');
    await userEvent.click(screen.getByRole('button', { name: 'Apply' }));
    await expect.element(screen.getByRole('alert')).toHaveTextContent('The start must be before the end.');
    expect(onChange).not.toHaveBeenCalled();

    await userEvent.fill(to, '2026-01-02T11:00');
    await userEvent.click(screen.getByRole('button', { name: 'Apply' }));
    expect(onChange).toHaveBeenCalledWith({
      kind: 'custom',
      from: new Date('2026-01-02T10:00').toISOString(),
      to: new Date('2026-01-02T11:00').toISOString(),
    });
  });

  it.each(['light', 'dark'] as const)('keeps the range line readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<TimeRangeControl value={DEFAULT_RANGE} onChange={vi.fn()} interval={interval} sizeBytes={1024} />);
    expect(textContrast(screen.getByText(/from minute summaries/).element())).toBeGreaterThanOrEqual(4.5);
  });
});
