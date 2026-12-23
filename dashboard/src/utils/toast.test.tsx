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

describe('toast', () => {
  it('shows a success toast with its title and description from outside React', async () => {
    const screen = await render(<App />);
    track(toast.success('Synthetic agent added', { description: 'Agent #9 is ready' }));

    await expect.element(screen.getByText('Synthetic agent added')).toBeVisible();
    await expect.element(screen.getByText('Agent #9 is ready')).toBeVisible();
    clear();
  });

  it('keeps an error until it is dismissed', async () => {
    const screen = await render(<App />);
    track(toast.error('Synthetic failure'));

    const message = screen.getByText('Synthetic failure');
    await expect.element(message).toBeVisible();
    await new Promise((resolve) => setTimeout(resolve, 600));
    await expect.element(message).toBeVisible();

    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }).first());
    await expect.element(message).not.toBeInTheDocument();
    clear();
  });

  it.each(['light', 'dark'] as const)('keeps toast text readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<App />);
    track(toast.success('Synthetic saved'));
    track(toast.error('Synthetic error'));

    const saved = screen.getByText('Synthetic saved');
    const error = screen.getByText('Synthetic error');
    await expect.element(saved).toBeVisible();
    await expect.element(error).toBeVisible();
    expect(textContrast(saved.element())).toBeGreaterThanOrEqual(4.5);
    expect(textContrast(error.element())).toBeGreaterThanOrEqual(4.5);
    clear();
  });
});
