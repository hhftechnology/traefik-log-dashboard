// Picks an option of a YADS Select the way a reader does: open it, choose it.
import { userEvent, type Locator } from 'vitest/browser';

interface Queries {
  getByRole: (role: 'combobox' | 'option', options: { name: string; exact?: boolean }) => Locator;
}

export async function pickOption(screen: Queries, label: string, option: string) {
  await userEvent.click(screen.getByRole('combobox', { name: label }));
  await userEvent.click(screen.getByRole('option', { name: option, exact: true }));
}
