// The records of the v1 log stream, one bounded buffer per agent, outside
// React so the view, the stream runner and the sign-out reset share them.
//
// Counts come from here, never from table rows: `loaded` is what the buffer
// holds (at most the display limit) and `received` is every record the
// stream delivered for the agent since it was opened, so a limit of 2,000
// over 5,000 records reads "2,000 loaded of 5,000 received".
//
// Pause stops the view, not the stream: records keep arriving into a
// pending queue of at most `limit` records. Resume adds them in order; if
// the queue overflowed, the records it dropped are shown as a gap.
import type { StreamEvent, StreamStatus } from '@/api/log-stream';
import { applyStreamEvent, initialCursor, startConnection, type CursorState, type GapNotice } from '@/utils/utils/log-cursor';
import { fromStreamEvent, type StreamLog } from '@/utils/utils/log-utils';

/** Gap notices kept per agent; older ones scroll away. */
const MAX_GAPS = 20;

export interface LogStoreState {
  agentId: string | null;
  /** The view: the newest records up to the limit, oldest first. Frozen while paused. */
  logs: StreamLog[];
  limit: number;
  paused: boolean;
  /** Records that arrived while paused and wait for resume. */
  pending: number;
  /** Records the stream delivered for this agent since it was opened. */
  received: number;
  gaps: GapNotice[];
  status: StreamStatus;
  /** The first connection attempt has an outcome (open, retrying or stopped). */
  settled: boolean;
  /** Some agent's stream has settled since sign-in, so the page has been shown. */
  everSettled: boolean;
  lastUpdate: Date | null;
  /** The view holds records restored from this browser's cache, not yet live. */
  isCached: boolean;
  /** Goes up on every reset, so the stream runner can restart. */
  resets: number;
}

interface AgentBuffer {
  cursor: CursorState;
  logs: StreamLog[];
  keys: Set<string>;
  pending: StreamLog[];
  overflow: number;
  received: number;
  gaps: GapNotice[];
  status: StreamStatus;
  settled: boolean;
  lastUpdate: Date | null;
  isCached: boolean;
}

export interface LogStoreOptions {
  /** Coalesces notifications while records stream in; 0 notifies at once. */
  notifyDelayMs?: number;
  limit?: number;
}

export function createLogStore(options: LogStoreOptions = {}) {
  const notifyDelayMs = options.notifyDelayMs ?? 100;
  const listeners = new Set<() => void>();
  const buffers = new Map<string, AgentBuffer>();
  let current: string | null = null;
  let limit = options.limit ?? 1000;
  let paused = false;
  let resets = 0;
  let everSettled = false;
  let timer: ReturnType<typeof setTimeout> | null = null;

  function buffer(agentId: string): AgentBuffer {
    let b = buffers.get(agentId);
    if (!b) {
      b = {
        cursor: initialCursor(agentId),
        logs: [],
        keys: new Set(),
        pending: [],
        overflow: 0,
        received: 0,
        gaps: [],
        status: { state: 'connecting' },
        settled: false,
        lastUpdate: null,
        isCached: false,
      };
      buffers.set(agentId, b);
    }
    return b;
  }

  function build(): LogStoreState {
    const b = current ? buffers.get(current) : undefined;
    return {
      agentId: current,
      logs: b ? b.logs.slice(-limit) : [],
      limit,
      paused,
      pending: b ? b.pending.length + b.overflow : 0,
      received: b?.received ?? 0,
      gaps: b ? [...b.gaps] : [],
      status: b?.status ?? { state: 'connecting' },
      settled: b?.settled ?? false,
      everSettled,
      lastUpdate: b?.lastUpdate ?? null,
      isCached: b?.isCached ?? false,
      resets,
    };
  }

  let snapshot: LogStoreState = build();

  function emit() {
    if (timer) {
      clearTimeout(timer);
      timer = null;
    }
    snapshot = build();
    for (const listener of listeners) listener();
  }

  /** Records stream in fast; the view hears about them at most every notifyDelayMs. */
  function emitSoon() {
    if (notifyDelayMs <= 0) {
      emit();
      return;
    }
    if (!timer) timer = setTimeout(emit, notifyDelayMs);
  }

  function addGap(b: AgentBuffer, gap: GapNotice) {
    b.gaps.push(gap);
    if (b.gaps.length > MAX_GAPS) b.gaps.splice(0, b.gaps.length - MAX_GAPS);
  }

  function dropOldest(b: AgentBuffer, keep: number) {
    if (b.logs.length <= keep) return;
    const drop = b.logs.splice(0, b.logs.length - keep);
    for (const log of drop) b.keys.delete(log.key);
  }

  function append(b: AgentBuffer, log: StreamLog) {
    b.logs.push(log);
    b.keys.add(log.key);
    // Trimmed in steps so each append stays cheap.
    if (b.logs.length > limit + Math.max(100, limit >> 2)) dropOldest(b, limit);
  }

  function flushPending(b: AgentBuffer) {
    if (b.overflow > 0) {
      addGap(b, { reason: 'paused_overflow', from: null, to: null, approxCount: b.overflow });
      b.overflow = 0;
    }
    for (const log of b.pending) append(b, log);
    b.pending = [];
  }

  return {
    getState: (): LogStoreState => snapshot,
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },

    /** Shows this agent's buffer; another agent's records and cursor stay its own. */
    select(agentId: string | null) {
      if (agentId === current) return;
      current = agentId;
      emit();
    },

    /** The agent's resume cursor, never another agent's. */
    cursorOf: (agentId: string): string | null => buffers.get(agentId)?.cursor.cursor ?? null,
    dropCursor(agentId: string) {
      buffer(agentId).cursor = initialCursor(agentId);
    },

    /** A connection opened: seq counts from 1 again. */
    connectionOpened(agentId: string) {
      const b = buffer(agentId);
      b.cursor = startConnection(b.cursor);
    },

    setStatus(agentId: string, status: StreamStatus) {
      const b = buffer(agentId);
      b.status = status;
      if (status.state !== 'connecting') {
        b.settled = true;
        everSettled = true;
      }
      if (agentId === current) emit();
    },

    ingest(agentId: string, event: StreamEvent) {
      const b = buffer(agentId);
      const { state, effects } = applyStreamEvent(b.cursor, event);
      b.cursor = state;
      let changed = false;
      for (const effect of effects) {
        if (effect.kind === 'gap') {
          addGap(b, effect.gap);
          changed = true;
        } else if (effect.kind === 'record') {
          const log = fromStreamEvent(effect.event);
          if (b.keys.has(log.key)) continue;
          b.received += 1;
          b.lastUpdate = new Date();
          b.isCached = false;
          changed = true;
          if (paused && agentId === current) {
            b.keys.add(log.key);
            b.pending.push(log);
            if (b.pending.length > limit) {
              const dropped = b.pending.shift();
              if (dropped) b.keys.delete(dropped.key);
              b.overflow += 1;
            }
          } else {
            append(b, log);
          }
        }
      }
      if (changed && agentId === current) emitSoon();
    },

    /** Records restored from this browser's cache, used only if nothing newer is held. */
    hydrate(agentId: string, logs: StreamLog[], cursor: string | null) {
      const b = buffer(agentId);
      if (b.logs.length > 0 || b.received > 0) return;
      for (const log of logs.slice(-limit)) append(b, log);
      if (cursor && !b.cursor.cursor) b.cursor = initialCursor(agentId, cursor);
      b.isCached = b.logs.length > 0;
      if (agentId === current) emit();
    },

    setPaused(next: boolean) {
      if (next === paused) return;
      paused = next;
      if (!paused) for (const b of buffers.values()) flushPending(b);
      emit();
    },

    setLimit(next: number) {
      if (!Number.isFinite(next) || next < 1 || Math.floor(next) === limit) return;
      limit = Math.floor(next);
      for (const b of buffers.values()) dropOldest(b, limit);
      emit();
    },

    /** "Load recent": drop this agent's records and cursor, so the stream starts again with the most recent ones. */
    reset(agentId: string) {
      buffers.delete(agentId);
      resets += 1;
      emit();
    },

    /** Sign-out and account change: drop every agent's records and cursors. */
    forgetAll() {
      buffers.clear();
      current = null;
      paused = false;
      everSettled = false;
      emit();
    },

    /** Sends any held notification now (tests, and before reading counts). */
    flush: () => emit(),
  };
}

export type LogStore = ReturnType<typeof createLogStore>;

export const logStore = createLogStore();
