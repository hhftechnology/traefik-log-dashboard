import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { Toast } from '@/yads/components/Toast';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import { toast, toastManager } from './toast';

function App() {
  return (
    <Toast.Provider toastManager={toastManager}>
      <div className="bg-surface-canvas p-4">Synthetic page</div>
      <Toast.Viewport />
    </Toast.Provider>
  );
}

const open: string[] = [];
function track(id: string) {
  open.push(id);
  return id;
}
function clear() {
  for (const id of open.splice(0)) toastManager.close(id);
}

// Base UI also announces each toast through a hidden live region, so the text
// appears twice; the visible card is the element that carries data-type.
function card(text: string): HTMLElement | undefined {
  return [...document.querySelectorAll<HTMLElement>('[data-type]')].find((element) => element.textContent === text);
}

describe('toast', () => {
  it('shows a success toast with its title and description from outside React', async () => {
    await render(<App />);
    track(toast.success('Synthetic agent added', { description: 'Agent #9 is ready' }));

    await expect.poll(() => card('Synthetic agent added')?.checkVisibility()).toBe(true);
    await expect.poll(() => card('Agent #9 is ready')?.checkVisibility()).toBe(true);
    clear();
  });

  it('keeps an error until it is dismissed', async () => {
    await render(<App />);
    track(toast.error('Synthetic failure'));

    await expect.poll(() => card('Synthetic failure')?.checkVisibility()).toBe(true);
    await new Promise((resolve) => setTimeout(resolve, 600));
    expect(card('Synthetic failure')?.checkVisibility()).toBe(true);

    // The stack is portalled to the body, outside the rendered container, so
    // the button is found inside the error card itself.
    const dismiss = card('Synthetic failure')!.querySelector<HTMLButtonElement>('button[aria-label="Dismiss"]');
    expect(dismiss).not.toBeNull();
    await userEvent.click(dismiss!);
    await expect.poll(() => card('Synthetic failure')).toBeUndefined();
    clear();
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
    clear();
  });
});
