// Where one agent's stream stands: its resume cursor and the last seq seen
// on the current connection. applyStreamEvent is pure, so the rules for
// checkpoint, gap and end events are tested without a network.
//
// A cursor belongs to exactly one agent. Events that name another agent are
// ignored, so a stray event can never move this agent's cursor, and the
// store keeps one CursorState per agent, so switching agents never sends
// one agent's cursor to another.
import type { GapEvent, LogEvent, StreamEvent } from '@/api/log-stream';

export interface CursorState {
  agentId: string;
  /** Opaque resume token for this agent; null starts with the most recent records. */
  cursor: string | null;
  /** seq of the last log event on the current connection; 0 before any. */
  lastSeq: number;
}

/** A stretch of records the view does not have, and why. */
export interface GapNotice {
  /** The server's reasons, plus two the client finds itself. */
  reason: GapEvent['reason'] | 'missing_seq' | 'paused_overflow';
  from: string | null;
  to: string | null;
  approxCount: number | null;
}

export type CursorEffect =
  | { kind: 'record'; event: LogEvent }
  | { kind: 'duplicate' }
  | { kind: 'gap'; gap: GapNotice }
  | { kind: 'end'; reason: string; retryAfterMs: number | null }
  | { kind: 'ignored' };

export function initialCursor(agentId: string, cursor: string | null = null): CursorState {
  return { agentId, cursor, lastSeq: 0 };
}

/** A new connection: seq counts from 1 again. */
export function startConnection(state: CursorState): CursorState {
  return { ...state, lastSeq: 0 };
}

export function applyStreamEvent(state: CursorState, event: StreamEvent): { state: CursorState; effects: CursorEffect[] } {
  switch (event.type) {
    case 'checkpoint': {
      if (event.data.agentId !== state.agentId) return { state, effects: [{ kind: 'ignored' }] };
      // A resumed stream opens with seq 0; any checkpoint moves the cursor.
      const lastSeq = event.data.seq === 0 ? 0 : Math.max(state.lastSeq, event.data.seq);
      return { state: { ...state, cursor: event.data.cursor, lastSeq }, effects: [] };
    }
    case 'log': {
      const { data } = event;
      if (data.agentId !== state.agentId) return { state, effects: [{ kind: 'ignored' }] };
      if (data.seq <= state.lastSeq) return { state, effects: [{ kind: 'duplicate' }] };
      const effects: CursorEffect[] = [];
      if (data.seq > state.lastSeq + 1) {
        // The server promises seq without holes; a hole it did not announce
        // is still shown, never hidden.
        effects.push({
          kind: 'gap',
          gap: { reason: 'missing_seq', from: null, to: data.record.timestamp, approxCount: data.seq - state.lastSeq - 1 },
        });
      }
      effects.push({ kind: 'record', event: data });
      return { state: { ...state, lastSeq: data.seq, cursor: event.id ?? state.cursor }, effects };
    }
    case 'gap': {
      const { data } = event;
      // The next log event follows afterSeq, so the gap is not counted twice.
      const lastSeq = Math.max(state.lastSeq, data.afterSeq);
      return {
        state: { ...state, lastSeq },
        effects: [{ kind: 'gap', gap: { reason: data.reason, from: data.from, to: data.to, approxCount: data.approxCount } }],
      };
    }
    case 'end': {
      const { data } = event;
      return {
        state: { ...state, cursor: data.resumeCursor ?? state.cursor },
        effects: [{ kind: 'end', reason: data.reason, retryAfterMs: data.retryAfterMs }],
      };
    }
    case 'error':
      // cursor_expired is followed by its gap event; nothing to move here.
      return { state, effects: [] };
  }
}
