// Streaming updates reach a chart at most once per interval. The first value
// after a quiet spell goes through at once; values that arrive while the
// interval runs wait, and only the newest of them is delivered when it ends.
// A chart therefore redraws at most once a second (the default) however fast
// buckets stream in, and never drops the last update. Pure and timer-driven,
// so it is tested without a browser.

export interface Batcher<T> {
  /** Offer a new value; it is delivered now or at the end of the interval. */
  push(value: T): void;
  /** Deliver the waiting value now, if any (for example when the range changes). */
  flush(): void;
  /** Stop: clear the timer and drop any waiting value. */
  cancel(): void;
}

export interface BatcherClock {
  now(): number;
  setTimeout(fn: () => void, ms: number): unknown;
  clearTimeout(handle: unknown): void;
}

const realClock: BatcherClock = {
  now: () => performance.now(),
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  clearTimeout: (handle) => globalThis.clearTimeout(handle as ReturnType<typeof setTimeout>),
};

export function createBatcher<T>(deliver: (value: T) => void, intervalMs: number, clock: BatcherClock = realClock): Batcher<T> {
  let last = Number.NEGATIVE_INFINITY;
  let timer: unknown = null;
  let waiting: { value: T } | null = null;

  const send = (value: T) => {
    last = clock.now();
    deliver(value);
  };

  const fire = () => {
    timer = null;
    if (!waiting) return;
    const { value } = waiting;
    waiting = null;
    send(value);
  };

  return {
    push(value) {
      const since = clock.now() - last;
      if (timer === null && since >= intervalMs) {
        send(value);
        return;
      }
      waiting = { value };
      if (timer === null) timer = clock.setTimeout(fire, Math.max(0, intervalMs - since));
    },
    flush() {
      if (timer !== null) clock.clearTimeout(timer);
      fire();
    },
    cancel() {
      if (timer !== null) clock.clearTimeout(timer);
      timer = null;
      waiting = null;
    },
  };
}
