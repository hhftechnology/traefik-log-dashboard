import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { useMountEffect } from './useMountEffect';
import { useDebounce } from './useDebounce';
import { useTabVisibility } from './useTabVisibility';

afterEach(() => {
  delete (document as { hidden?: boolean }).hidden;
});

describe('useMountEffect', () => {
  it('runs once on mount, not on re-render, and cleans up on unmount', async () => {
    const run = vi.fn();
    const cleanup = vi.fn();
    function Probe() {
      const [count, setCount] = useState(0);
      useMountEffect(() => {
        run();
        return cleanup;
      });
      return (
        <button type="button" onClick={() => setCount(count + 1)}>
          clicked {count}
        </button>
      );
    }

    const screen = await render(<Probe />);
    await userEvent.click(screen.getByRole('button'));
    await expect.element(screen.getByText('clicked 1')).toBeVisible();
    expect(run).toHaveBeenCalledTimes(1);

    await screen.unmount();
    expect(cleanup).toHaveBeenCalledTimes(1);
  });
});

describe('useDebounce', () => {
  it('returns the last value only after the delay', async () => {
    function Probe() {
      const [value, setValue] = useState('');
      const debounced = useDebounce(value, 150);
      return (
        <>
          <input aria-label="query" value={value} onChange={(event) => setValue(event.target.value)} />
          <output>debounced:{debounced}</output>
        </>
      );
    }

    const screen = await render(<Probe />);
    await userEvent.type(screen.getByRole('textbox', { name: 'query' }), 'abc');
    expect(screen.getByRole('status').element().textContent).toBe('debounced:');
    await expect.poll(() => screen.getByRole('status').element().textContent, { timeout: 1000 }).toBe('debounced:abc');
  });
});

describe('useTabVisibility', () => {
  it('follows the document visibility and stops listening on unmount', async () => {
    function Probe() {
      return <p>{useTabVisibility() ? 'visible' : 'hidden'}</p>;
    }
    const setHidden = (hidden: boolean) => {
      Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden });
      document.dispatchEvent(new Event('visibilitychange'));
    };

    const remove = vi.spyOn(document, 'removeEventListener');
    const screen = await render(<Probe />);
    await expect.element(screen.getByText('visible')).toBeVisible();

    setHidden(true);
    await expect.element(screen.getByText('hidden')).toBeInTheDocument();
    setHidden(false);
    await expect.element(screen.getByText('visible')).toBeVisible();

    await screen.unmount();
    expect(remove).toHaveBeenCalledWith('visibilitychange', expect.any(Function));
    remove.mockRestore();
  });
});
