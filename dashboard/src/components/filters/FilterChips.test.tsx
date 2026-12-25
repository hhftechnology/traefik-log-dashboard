// The chips of the filters that are on: empty, populated, removal by
// keyboard, disabled conditions left out, and both themes.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { FilterCondition } from '@/utils/types/filter';
import FilterChips from './FilterChips';

const slow: FilterCondition = {
  id: 'slow',
  name: 'Slow',
  enabled: true,
  type: 'response-time',
  operator: 'greater_than',
  field: 'Duration',
  value: '500',
  mode: 'exclude',
};
const off: FilterCondition = { ...slow, id: 'off', value: '900', enabled: false };

describe('FilterChips', () => {
  it('says when no filter is on', async () => {
    const screen = await render(<FilterChips conditions={[off]} onRemoveCondition={vi.fn()} />);
    await expect.element(screen.getByText('No filters on: every loaded request is shown.')).toBeVisible();
  });

  it('shows each filter that is on and each hidden service', async () => {
    const screen = await render(
      <FilterChips conditions={[slow, off]} hiddenServices={['probe@docker']} onRemoveCondition={vi.fn()} />,
    );
    const list = screen.getByRole('list', { name: 'Filters on' });
    await expect.element(list).toMatchTextContent('Hide: Response time more than 500 ms');
    await expect.element(list).toMatchTextContent('Hidden service: probe@docker');
    await expect.element(list).not.toMatchTextContent('900');
  });

  it('removes a filter from the keyboard', async () => {
    const onRemoveCondition = vi.fn();
    const onRemoveService = vi.fn();
    const screen = await render(
      <>
        <button type="button">before</button>
        <FilterChips conditions={[slow]} hiddenServices={['probe@docker']} onRemoveCondition={onRemoveCondition} onRemoveService={onRemoveService} />
      </>,
    );
    await userEvent.click(screen.getByRole('button', { name: 'before' }));
    await userEvent.tab();
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Remove filter Hide: Response time more than 500 ms' }).element());
    await userEvent.keyboard('{Enter}');
    expect(onRemoveCondition).toHaveBeenCalledWith('slow');
    await userEvent.tab();
    await userEvent.keyboard(' ');
    expect(onRemoveService).toHaveBeenCalledWith('probe@docker');
  });

  it('clears every filter at once', async () => {
    const onClear = vi.fn();
    const screen = await render(<FilterChips conditions={[slow]} onRemoveCondition={vi.fn()} onClear={onClear} />);
    await userEvent.click(screen.getByRole('button', { name: 'Clear all' }));
    expect(onClear).toHaveBeenCalledOnce();
  });

  it.each(['light', 'dark'] as const)('keeps chips readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<FilterChips conditions={[slow]} onRemoveCondition={vi.fn()} />);
    expect(textContrast(screen.getByText('Hide: Response time more than 500 ms').element())).toBeGreaterThanOrEqual(4.5);
  });
});
