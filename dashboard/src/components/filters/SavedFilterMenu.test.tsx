// Saved filter sets on screen: none yet, save, a name in use, apply, update,
// rename from the keyboard, default, delete with a second step, signed out,
// and both themes.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { FilterCondition } from '@/utils/types/filter';
import { createSavedFilterStore, type SavedFilterContent } from '@/utils/stores/saved-filter-store';
import SavedFilterMenu from './SavedFilterMenu';

const clientErrors: FilterCondition = {
  id: 'c1',
  name: 'Client errors',
  enabled: true,
  type: 'status',
  operator: 'equals',
  field: 'DownstreamStatus',
  value: '4xx',
  mode: 'include',
};
const current: SavedFilterContent = { customConditions: [clientErrors], hiddenServices: ['probe@docker'] };

function memoryStorage() {
  const data = new Map<string, string>();
  return { getItem: (key: string) => data.get(key) ?? null, setItem: (key: string, value: string) => void data.set(key, value) };
}

async function open(userId: string | null = 'user-a') {
  let n = 0;
  const store = createSavedFilterStore({ storage: memoryStorage(), session: memoryStorage(), newId: () => `set-${(n += 1)}` });
  const onApply = vi.fn<(content: SavedFilterContent, name: string) => void>();
  const screen = await render(<SavedFilterMenu userId={userId} current={current} onApply={onApply} store={store} />);
  return { screen, store, onApply };
}

async function saveAs(screen: Awaited<ReturnType<typeof open>>['screen'], name: string) {
  await userEvent.fill(screen.getByRole('textbox', { name: 'Save the filters on now as' }), name);
  await userEvent.click(screen.getByRole('button', { name: 'Save', exact: true }));
}

describe('SavedFilterMenu', () => {
  it('asks a signed-out visitor to sign in', async () => {
    const { screen } = await open(null);
    await expect.element(screen.getByText('Sign in to save filters.')).toBeVisible();
  });

  it('says when nothing is saved yet', async () => {
    const { screen } = await open();
    await expect.element(screen.getByText(/No saved filters yet/)).toBeVisible();
  });

  it('saves the filters on now and lists them', async () => {
    const { screen, store } = await open();
    await saveAs(screen, 'Errors only');
    const list = screen.getByRole('list', { name: 'Your saved filters' });
    await expect.element(list).toMatchTextContent('Errors only');
    await expect.element(list).toMatchTextContent('2 filters');
    expect(store.list('user-a')[0]).toMatchObject(current);
  });

  it('refuses a name already used', async () => {
    const { screen } = await open();
    await saveAs(screen, 'Errors only');
    await saveAs(screen, 'errors ONLY');
    await expect.element(screen.getByText('You already have a saved filter with this name.')).toBeVisible();
  });

  it('applies a set', async () => {
    const { screen, onApply } = await open();
    await saveAs(screen, 'Errors only');
    await userEvent.click(screen.getByRole('button', { name: 'Apply Errors only' }));
    expect(onApply).toHaveBeenCalledWith(current, 'Errors only');
    await expect.element(screen.getByRole('status')).toHaveTextContent('Applied "Errors only".');
  });

  it('renames from the keyboard, and Escape cancels', async () => {
    const { screen, store } = await open();
    await saveAs(screen, 'Errors only');
    await userEvent.click(screen.getByRole('button', { name: 'Rename Errors only' }));
    await userEvent.keyboard('{Control>}a{/Control}Client errors{Enter}');
    expect(store.list('user-a')[0].name).toBe('Client errors');
    await userEvent.click(screen.getByRole('button', { name: 'Rename Client errors' }));
    await userEvent.keyboard('{Escape}');
    await expect.element(screen.getByRole('button', { name: 'Rename Client errors' })).toBeVisible();
  });

  it('makes a set the default and deletes it in two steps', async () => {
    const { screen, store } = await open();
    await saveAs(screen, 'Errors only');
    await userEvent.click(screen.getByRole('button', { name: 'Make Errors only the default' }));
    expect(store.defaultId('user-a')).toBe('set-1');
    await expect.element(screen.getByText('Default', { exact: true })).toBeVisible();
    await userEvent.click(screen.getByRole('button', { name: 'Delete Errors only', exact: true }));
    expect(store.list('user-a')).toHaveLength(1);
    await userEvent.click(screen.getByRole('button', { name: 'Delete Errors only for good' }));
    expect(store.list('user-a')).toHaveLength(0);
    expect(store.defaultId('user-a')).toBeNull();
  });

  it.each(['light', 'dark'] as const)('keeps names readable in the %s theme', async (theme) => {
    setTheme(theme);
    const { screen } = await open();
    await saveAs(screen, 'Errors only');
    expect(textContrast(screen.getByText('Errors only', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
  });
});
