// The filter builder: a new filter from the keyboard, invalid values and
// repeats refused with the reason (#168), editing (#121), the kinds that
// change the comparison, common values on screen (#54, D#55) and both themes.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { FilterCondition } from '@/utils/types/filter';
import FilterBuilder, { type FilterBuilderProps } from './FilterBuilder';

const clientErrors: FilterCondition = {
  id: 'c1',
  name: 'Client errors',
  enabled: true,
  type: 'status',
  operator: 'equals',
  field: 'DownstreamStatus',
  value: '4xx',
  mode: 'exclude',
};

async function open(props: Partial<FilterBuilderProps> = {}) {
  const onSubmit = vi.fn<(condition: FilterCondition) => void>();
  const screen = await render(<FilterBuilder existing={[]} onSubmit={onSubmit} newId={() => 'new-1'} {...props} />);
  return { screen, onSubmit };
}

describe('FilterBuilder', () => {
  it('adds a status filter from the keyboard alone', async () => {
    const { screen, onSubmit } = await open();
    await userEvent.click(screen.getByRole('textbox', { name: 'Value' }));
    await userEvent.keyboard('5xx');
    await userEvent.keyboard('{Enter}');
    expect(onSubmit).toHaveBeenCalledWith({
      id: 'new-1',
      name: 'Hide: Status is 5xx',
      enabled: true,
      type: 'status',
      operator: 'equals',
      field: 'DownstreamStatus',
      value: '5xx',
      description: undefined,
      mode: 'exclude',
    });
  });

  it('refuses a value it cannot use and says why', async () => {
    const { screen, onSubmit } = await open();
    await userEvent.fill(screen.getByRole('textbox', { name: 'Value' }), '42');
    await userEvent.click(screen.getByRole('button', { name: 'Add filter' }));
    await expect.element(screen.getByText('Enter a status code from 100 to 599, or a class such as 4xx.')).toBeVisible();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('refuses the same filter written another way, issue 168', async () => {
    const { screen, onSubmit } = await open({ existing: [clientErrors] });
    await userEvent.fill(screen.getByRole('textbox', { name: 'Value' }), '4XX');
    await userEvent.click(screen.getByRole('button', { name: 'Add filter' }));
    await expect.element(screen.getByText('This filter is already on: Hide: Status is 4xx.')).toBeVisible();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('edits a filter, keeping its id, without counting itself as a repeat, issue 121', async () => {
    const { screen, onSubmit } = await open({ existing: [clientErrors], editing: clientErrors });
    await expect.element(screen.getByRole('textbox', { name: 'Value' })).toHaveValue('4xx');
    await userEvent.fill(screen.getByRole('textbox', { name: 'Value' }), '404');
    await userEvent.click(screen.getByRole('button', { name: 'Save filter' }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ id: 'c1', value: '404', name: 'Client errors' }));
  });

  it('offers "more than" and "less than" for response time, issue 171', async () => {
    const { screen, onSubmit } = await open();
    await userEvent.click(screen.getByRole('combobox', { name: 'Filter by' }));
    await userEvent.click(screen.getByRole('option', { name: 'Response time' }));
    await expect.element(screen.getByRole('combobox', { name: 'Comparison' })).toHaveTextContent('more than');
    await userEvent.fill(screen.getByRole('textbox', { name: 'Value' }), '500');
    await userEvent.click(screen.getByRole('button', { name: 'Add filter' }));
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        type: 'response-time',
        operator: 'greater_than',
        value: '500',
        name: 'Hide: Response time more than 500 ms',
      }),
    );
  });

  it('needs no value for requests with no router or service, issue 119', async () => {
    const { screen, onSubmit } = await open();
    await userEvent.click(screen.getByRole('combobox', { name: 'Filter by' }));
    await userEvent.click(screen.getByRole('option', { name: 'No router or service' }));
    await expect.element(screen.getByRole('textbox', { name: 'Value' })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole('combobox', { name: 'Matching requests' }));
    await userEvent.click(screen.getByRole('option', { name: 'Show only them' }));
    await userEvent.click(screen.getByRole('button', { name: 'Add filter' }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ type: 'missing-route', mode: 'include', value: '' }));
  });

  it('offers the common values on screen with their counts (#54)', async () => {
    const facets = (type: FilterCondition['type']) =>
      type === 'status' ? [{ value: '404', count: 12 }, { value: '500', count: 3 }] : [];
    const { screen } = await open({ facets });
    await userEvent.click(screen.getByRole('button', { name: 'Use 404, 12 requests' }));
    await expect.element(screen.getByRole('textbox', { name: 'Value' })).toHaveValue('404');
  });

  it('shows no common values when nothing is on screen', async () => {
    const { screen } = await open({ facets: () => [] });
    await expect.element(screen.getByRole('group', { name: 'Common values on screen' })).not.toBeInTheDocument();
  });

  it.each(['light', 'dark'] as const)('keeps its labels readable in the %s theme', async (theme) => {
    setTheme(theme);
    const { screen } = await open();
    expect(textContrast(screen.getByText('Filter by', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(screen.getByText('Value', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
  });
});
