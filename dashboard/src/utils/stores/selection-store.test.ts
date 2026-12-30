// The shared selection (D#184): one pick notifies every view once, a view
// reading another part sees no change, the same pick again changes nothing,
// and an agent switch or sign-out clears it.
import { describe, expect, it } from 'vitest';
import { createSelectionStore, type Selection, type SelectionStore } from './selection-store';

/**
 * A view as useSyncExternalStore runs it: on each notification it reads its
 * part and renders only when that part is a different value.
 */
function view<K extends keyof Selection>(store: SelectionStore, key: K) {
  const seen = { notified: 0, renders: 0, value: store.getState()[key] };
  store.subscribe(() => {
    seen.notified += 1;
    const next = store.getState()[key];
    if (!Object.is(next, seen.value)) {
      seen.value = next;
      seen.renders += 1;
    }
  });
  return seen;
}

describe('selection store', () => {
  it('selecting a country notifies each subscribed view once and re-renders only the country views', () => {
    const store = createSelectionStore();
    store.setAgent('agt_a');
    const table = view(store, 'country');
    const map = view(store, 'country');
    const ranking = view(store, 'country');
    const services = view(store, 'service');
    const timeline = view(store, 'bucket');

    store.toggle('country', 'FR');

    for (const v of [table, map, ranking, services, timeline]) expect(v.notified).toBe(1);
    expect([table.renders, map.renders, ranking.renders]).toEqual([1, 1, 1]);
    expect(services.renders).toBe(0);
    expect(timeline.renders).toBe(0);
    expect(table.value).toBe('FR');
  });

  it('the same selection again notifies nobody', () => {
    const store = createSelectionStore();
    store.select({ country: 'FR', bucket: { start: 60_000, stepMs: 60_000 } });
    const map = view(store, 'country');
    const timeline = view(store, 'bucket');
    store.select({ country: 'FR' });
    store.select({ bucket: { start: 60_000, stepMs: 60_000 } });
    expect(map.notified).toBe(0);
    expect(timeline.notified).toBe(0);
  });

  it('a new bucket object with the same start keeps the old object for readers', () => {
    const store = createSelectionStore();
    store.select({ bucket: { start: 0, stepMs: 1000 }, service: 'a@docker' });
    const before = store.getState().bucket;
    store.select({ bucket: { start: 0, stepMs: 1000 }, service: 'b@docker' });
    expect(store.getState().bucket).toBe(before);
  });

  it('toggle clears a value that is already selected', () => {
    const store = createSelectionStore();
    store.toggle('service', 'app@docker');
    expect(store.getState().service).toBe('app@docker');
    store.toggle('service', 'app@docker');
    expect(store.getState().service).toBeNull();
    store.toggle('bucket', { start: 5, stepMs: 1 });
    store.toggle('bucket', { start: 5, stepMs: 1 });
    expect(store.getState().bucket).toBeNull();
  });

  it('switching agents clears every part, once; the same agent again keeps it', () => {
    const store = createSelectionStore();
    store.setAgent('agt_a');
    store.select({ country: 'DE', service: 'app@docker', bucket: { start: 0, stepMs: 60_000 } });
    const country = view(store, 'country');
    store.setAgent('agt_a');
    expect(country.notified).toBe(0);

    store.setAgent('agt_b');
    expect(country.notified).toBe(1);
    expect(store.getState()).toEqual({ agentId: 'agt_b', country: null, service: null, bucket: null });

    // Back to the first agent: its old pick does not come back.
    store.setAgent('agt_a');
    expect(store.getState().country).toBeNull();
  });

  it('clear and reset empty the selection; a removed listener hears nothing', () => {
    const store = createSelectionStore();
    let calls = 0;
    const stop = store.subscribe(() => {
      calls += 1;
    });
    store.setAgent('agt_a');
    store.select({ service: 'app@docker' });
    store.clear();
    expect(store.getState()).toMatchObject({ agentId: 'agt_a', service: null });
    store.select({ country: 'US' });
    store.reset();
    expect(store.getState()).toEqual({ agentId: null, country: null, service: null, bucket: null });
    expect(calls).toBe(5);
    stop();
    store.select({ country: 'US' });
    expect(calls).toBe(5);
  });
});
