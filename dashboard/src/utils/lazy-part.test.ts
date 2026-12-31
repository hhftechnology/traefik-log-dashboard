import { afterAll, beforeEach, describe, expect, it, vi } from 'vitest';

let part: typeof import('./lazy-part');
const loadPart: typeof part.loadPart = (load, options) => part.loadPart(load, { refresh, ...options });

const pause = vi.fn(async () => {});
const reload = vi.fn();
const refresh = vi.fn(async () => {});
const gone = new TypeError('Importing a module script failed.');

const kept = new Map<string, string>();
vi.stubGlobal('sessionStorage', { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => kept.set(k, v) });
afterAll(() => vi.unstubAllGlobals());

beforeEach(async () => {
  // Each test is a new page: what the module remembers starts empty.
  vi.resetModules();
  part = await import('./lazy-part');
  kept.clear();
  refresh.mockClear();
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

  it('downloads what failed afresh, then reloads the page once', async () => {
    const steps: string[] = [];
    void loadPart(async () => Promise.reject(gone), {
      pause,
      refresh: async () => void steps.push('refresh'),
      reload: () => void steps.push('reload'),
    });
    await vi.waitFor(() => expect(steps).toEqual(['refresh', 'reload']));
  });

  it('lets the error show when the reload did not help, and does not reload for ever', async () => {
    kept.set('tld-part-reload', String(Date.now() - 1000));
    const error = new TypeError('gone again');
    await expect(loadPart(async () => Promise.reject(error), { pause, reload })).rejects.toBe(error);
    expect(reload).not.toHaveBeenCalled();
    // The next page the person asks for finds a fresh copy.
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(part.isPartFailure(error)).toBe(true);
    expect(part.isPartFailure(new TypeError('something else'))).toBe(false);
  });

  it('keeps a second failed part waiting while the page reloads', async () => {
    const load = async () => Promise.reject(gone);
    const settled = vi.fn();
    void loadPart(load, { pause, reload }).then(settled, settled);
    void loadPart(load, { pause, reload }).then(settled, settled);
    await vi.waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
    void loadPart(load, { pause, reload }).then(settled, settled);
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(settled).not.toHaveBeenCalled();
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it('does not reload while offline', async () => {
    vi.stubGlobal('navigator', { onLine: false });
    await expect(loadPart(async () => Promise.reject(gone), { pause, reload })).rejects.toBe(gone);
    expect(reload).not.toHaveBeenCalled();
    vi.stubGlobal('navigator', { onLine: true });
  });
});

describe('partAddress', () => {
  const from = 'https://dash.example.test/logs/assets/index-abc.js';
  const read = (source: string) => part.partAddress({ toString: () => source } as unknown as () => Promise<unknown>, from);

  it('reads the file from the import, as the build writes it', () => {
    const file = 'https://dash.example.test/logs/assets/GeoMap-x1.js';
    expect(read('()=>import(`./GeoMap-x1.js`)')).toBe(file);
    expect(read('()=>p(()=>import("./GeoMap-x1.js").then(e=>e.t),m([1,2]))')).toBe(file);
  });

  it('gives nothing when it can not tell', () => {
    expect(read('()=>load()')).toBeNull();
    expect(read('()=>import(`./${name}.js`)')).toBeNull();
    expect(read('()=>import("some-package")')).toBeNull();
  });
});
