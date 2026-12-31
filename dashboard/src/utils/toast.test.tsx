import { afterEach, describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { Toast } from '@/yads/components/Toast';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { toast, toastManager } from './toast';

function App() {
  return (
    <Toast.Provider toastManager={toastManager}>
      <div className="bg-surface-canvas p-4">
        <button type="button">Synthetic page button</button>
      </div>
      <Toast.Viewport />
    </Toast.Provider>
  );
}

// Every toast is closed after each test, whether it passed or not, so none is
// left over in the next one.
const open: string[] = [];
function track(id: string) {
  open.push(id);
  return id;
}
afterEach(() => {
  for (const id of open.splice(0)) toastManager.close(id);
  setTheme('light');
});

// Base UI also announces each toast through a hidden live region, so the text
// appears twice; the visible card is the element that carries data-type.
function card(text: string): HTMLElement | undefined {
  return [...document.querySelectorAll<HTMLElement>('[data-type]')].find((element) => element.textContent === text);
}

function dismissOf(text: string): HTMLButtonElement {
  // The stack is portalled to the body, outside the rendered container, so
  // the button is found inside its own card.
  const button = card(text)?.querySelector<HTMLButtonElement>('button[aria-label="Dismiss"]');
  if (!button) throw new Error(`no dismiss button on "${text}"`);
  return button;
}

function viewport(): HTMLElement {
  return document.querySelector<HTMLElement>('[role="region"][aria-label="Notifications"]')!;
}

function pageButton(): HTMLButtonElement {
  return [...document.querySelectorAll('button')].find((button) => button.textContent === 'Synthetic page button')!;
}

// Presses Tab until the element has focus. Focus must stay inside the
// notifications on the way there.
async function tabTo(element: HTMLElement) {
  for (let presses = 0; presses < 8; presses += 1) {
    await userEvent.keyboard('{Tab}');
    if (document.activeElement === element) return;
    expect(viewport().contains(document.activeElement)).toBe(true);
  }
  throw new Error('Tab did not reach the element');
}

// What axe reports as aria-hidden-focus. Base UI's focus guards are left out:
// they pass focus on at once and hold nothing to operate.
function hiddenButFocusable(): string[] {
  return [...document.querySelectorAll<HTMLElement>('[aria-hidden="true"], [aria-hidden="true"] *')]
    .filter((element) => element.tabIndex >= 0 && element.checkVisibility() && !element.hasAttribute('data-base-ui-focus-guard'))
    .map((element) => element.outerHTML.slice(0, 120));
}

describe('toast', () => {
  it('shows a success toast with its title and description from outside React', async () => {
    await render(<App />);
    track(toast.success('Synthetic agent added', { description: 'Agent #9 is ready' }));

    await expect.poll(() => card('Synthetic agent added')?.checkVisibility()).toBe(true);
    await expect.poll(() => card('Agent #9 is ready')?.checkVisibility()).toBe(true);
  });

  it('keeps an error after a success toast has timed out', async () => {
    await render(<App />);
    track(toast.success('Synthetic saved'));
    track(toast.error('Synthetic failure'));
    await expect.poll(() => card('Synthetic saved')?.checkVisibility()).toBe(true);

    await expect.poll(() => card('Synthetic saved'), { timeout: 10_000 }).toBeUndefined();
    expect(card('Synthetic failure')?.checkVisibility()).toBe(true);
  });

  it('dismisses an error with the pointer', async () => {
    await render(<App />);
    track(toast.error('Synthetic failure'));
    await expect.poll(() => card('Synthetic failure')?.checkVisibility()).toBe(true);

    await userEvent.click(dismissOf('Synthetic failure'));
    await expect.poll(() => card('Synthetic failure')).toBeUndefined();
  });

  it('opens a collapsed stack under the pointer to reach an error behind another toast', async () => {
    await render(<App />);
    track(toast.error('Synthetic first failure'));
    track(toast.error('Synthetic second failure'));
    await expect.poll(() => card('Synthetic second failure')?.checkVisibility()).toBe(true);
    expect(dismissOf('Synthetic first failure').tabIndex).toBe(-1);

    await userEvent.hover(card('Synthetic second failure')!);
    await expect.poll(() => dismissOf('Synthetic first failure').tabIndex).toBe(0);
    await userEvent.click(dismissOf('Synthetic first failure'));
    await expect.poll(() => card('Synthetic first failure')).toBeUndefined();
    expect(card('Synthetic second failure')?.checkVisibility()).toBe(true);
  });

  it.each([
    ['Enter', '{Enter}'],
    ['Space', ' '],
  ])('dismisses an error with F6, Tab and %s', async (_name, key) => {
    await render(<App />);
    pageButton().focus();
    track(toast.error('Synthetic failure'));
    await expect.poll(() => card('Synthetic failure')?.checkVisibility()).toBe(true);
    expect(document.activeElement).toBe(pageButton());

    await userEvent.keyboard('{F6}');
    await expect.poll(() => document.activeElement).toBe(viewport());

    await tabTo(dismissOf('Synthetic failure'));
    await userEvent.keyboard(key);
    await expect.poll(() => card('Synthetic failure')).toBeUndefined();
    await expect.poll(() => document.activeElement).toBe(pageButton());
  });

  it('dismisses the focused error with Escape and returns to the page', async () => {
    await render(<App />);
    pageButton().focus();
    track(toast.error('Synthetic failure'));
    await expect.poll(() => card('Synthetic failure')?.checkVisibility()).toBe(true);

    await userEvent.keyboard('{F6}');
    await expect.poll(() => document.activeElement).toBe(viewport());
    await tabTo(card('Synthetic failure')!);
    await userEvent.keyboard('{Escape}');
    await expect.poll(() => card('Synthetic failure')).toBeUndefined();
    await expect.poll(() => document.activeElement).toBe(pageButton());
  });

  it('reaches the dismiss button of each error in a stack', async () => {
    await render(<App />);
    pageButton().focus();
    track(toast.error('Synthetic first failure'));
    track(toast.error('Synthetic second failure'));
    await expect.poll(() => card('Synthetic second failure')?.checkVisibility()).toBe(true);

    await userEvent.keyboard('{F6}');
    await expect.poll(() => document.activeElement).toBe(viewport());
    await tabTo(dismissOf('Synthetic first failure'));
    await userEvent.keyboard('{Enter}');
    await expect.poll(() => card('Synthetic first failure')).toBeUndefined();
    expect(card('Synthetic second failure')?.checkVisibility()).toBe(true);
  });

  it.each([
    ['light', 1],
    ['light', 3],
    ['dark', 1],
    ['dark', 3],
  ] as const)('hides nothing focusable from a screen reader in the %s theme with %i toasts', async (theme, toasts) => {
    setTheme(theme);
    await render(<App />);
    for (let i = 1; i <= toasts; i += 1) track(toast.error(`Synthetic failure ${i}`));
    await expect.poll(() => card(`Synthetic failure ${toasts}`)?.checkVisibility()).toBe(true);
    expect(hiddenButFocusable()).toEqual([]);

    await userEvent.keyboard('{F6}');
    await expect.poll(() => document.activeElement).toBe(viewport());
    await expect.poll(() => dismissOf('Synthetic failure 1').tabIndex).toBe(0);
    expect(hiddenButFocusable()).toEqual([]);
  });

  it.each(['light', 'dark'] as const)('keeps toast text readable in the %s theme', async (theme) => {
    setTheme(theme);
    await render(<App />);
    track(toast.success('Synthetic saved'));
    track(toast.error('Synthetic error'));

    await expect.poll(() => card('Synthetic saved')?.checkVisibility()).toBe(true);
    await expect.poll(() => card('Synthetic error')?.checkVisibility()).toBe(true);
    expect(textContrast(card('Synthetic saved')!)).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(card('Synthetic error')!)).toBeGreaterThanOrEqual(4.5);
  });
});
