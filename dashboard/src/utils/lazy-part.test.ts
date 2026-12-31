import { afterAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { loadPart } from './lazy-part';

const pause = vi.fn(async () => {});
const reload = vi.fn();
const gone = new TypeError('Importing a module script failed.');

const kept = new Map<string, string>();
vi.stubGlobal('sessionStorage', { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => kept.set(k, v) });
afterAll(() => vi.unstubAllGlobals());

beforeEach(() => {
  kept.clear();
  pause.mockClear();
  reload.mockClear();
});

describe('loadPart', () => {
  it('gives back what was loaded, without waiting', async () => {
    await expect(loadPart(async () => 'part', { pause, reload })).resolves.toBe('part');
    expect(pause).not.toHaveBeenCalled();
  });

  it('tries a failed load once more', async () => {
    const load = vi.fn<() => Promise<string>>().mockRejectedValueOnce(gone).mockResolvedValue('part');
    await expect(loadPart(load, { pause, reload })).resolves.toBe('part');
    expect(load).toHaveBeenCalledTimes(2);
    expect(reload).not.toHaveBeenCalled();
  });

  it('says nothing while the page is being left', async () => {
    let landed = () => {};
    const load = vi.fn(async () => Promise.reject(gone));
    const settled = vi.fn();
    void loadPart(load, { reload, isLeaving: () => true, pause: () => new Promise((resolve) => (landed = resolve)) }).then(settled, settled);
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(load).toHaveBeenCalledTimes(1);
    expect(settled).not.toHaveBeenCalled();
    expect(reload).not.toHaveBeenCalled();
    landed();
  });

  it('reloads the page once when the file is gone, then lets the error show', async () => {
    const load = async () => Promise.reject(gone);
    void loadPart(load, { pause, reload });
    await vi.waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
    await expect(loadPart(load, { pause, reload })).rejects.toBe(gone);
    expect(reload).toHaveBeenCalledTimes(1);
  });
});
