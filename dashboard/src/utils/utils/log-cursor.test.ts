// The resume rules of one agent's stream: checkpoint, gap and end events
// move the cursor and the seq count, and nothing from another agent does.
import { describe, expect, it } from 'vitest';
import type { StreamEvent } from '@/api/log-stream';
import { streamLogEvent as logEvent } from '@/test/stream-fixtures';
import { applyStreamEvent, initialCursor, startConnection } from './log-cursor';

const AGENT = 'agt-a';

const checkpoint = (seq: number, cursor: string, agentId = AGENT): StreamEvent => ({
  type: 'checkpoint',
  id: cursor,
  data: { seq, cursor, agentId, at: '2026-01-02T03:04:06.000Z' },
});

describe('applyStreamEvent', () => {
  it('moves the cursor with each log event and counts seq', () => {
    let state = initialCursor(AGENT);
    ({ state } = applyStreamEvent(state, logEvent(AGENT, 1, 1)));
    const { state: next, effects } = applyStreamEvent(state, logEvent(AGENT, 2, 2));
    expect(next).toEqual({ agentId: AGENT, cursor: `cur_${AGENT}_2`, lastSeq: 2 });
    expect(effects.map((e) => e.kind)).toEqual(['record']);
  });

  it('a checkpoint moves the cursor; seq 0 opens a resumed connection', () => {
    let state = applyStreamEvent(initialCursor(AGENT), logEvent(AGENT, 1, 1)).state;
    state = applyStreamEvent(state, checkpoint(1, 'cp_1')).state;
    expect(state).toMatchObject({ cursor: 'cp_1', lastSeq: 1 });
    state = applyStreamEvent(startConnection(state), checkpoint(0, 'cp_1')).state;
    expect(state.lastSeq).toBe(0);
    const { effects } = applyStreamEvent(state, logEvent(AGENT, 2, 1));
    expect(effects.map((e) => e.kind)).toEqual(['record']);
  });

  it('drops a log event whose seq was already seen on this connection', () => {
    const state = applyStreamEvent(applyStreamEvent(initialCursor(AGENT), logEvent(AGENT, 1, 1)).state, logEvent(AGENT, 2, 2)).state;
    expect(applyStreamEvent(state, logEvent(AGENT, 1, 1)).effects).toEqual([{ kind: 'duplicate' }]);
  });

  it('shows a hole in seq the server did not announce as a gap', () => {
    const state = applyStreamEvent(initialCursor(AGENT), logEvent(AGENT, 1, 1)).state;
    const { effects } = applyStreamEvent(state, logEvent(AGENT, 5, 5));
    expect(effects[0]).toMatchObject({ kind: 'gap', gap: { reason: 'missing_seq', approxCount: 3 } });
    expect(effects[1]).toMatchObject({ kind: 'record' });
  });

  it('a gap event is passed on and its afterSeq is not counted as missing again', () => {
    const state = applyStreamEvent(initialCursor(AGENT), logEvent(AGENT, 1, 1)).state;
    const gap: StreamEvent = {
      type: 'gap',
      data: { reason: 'rotated', afterSeq: 1, source: null, from: '2026-01-02T03:04:05.702Z', to: '2026-01-02T03:04:07.000Z', skippedBytes: 4096, approxCount: null },
    };
    const after = applyStreamEvent(state, gap);
    expect(after.effects).toEqual([
      { kind: 'gap', gap: { reason: 'rotated', from: '2026-01-02T03:04:05.702Z', to: '2026-01-02T03:04:07.000Z', approxCount: null } },
    ]);
    expect(applyStreamEvent(after.state, logEvent(AGENT, 9, 2)).effects.map((e) => e.kind)).toEqual(['record']);
  });

  it('an end event sets the resume cursor, or keeps the own one when it has none', () => {
    const state = applyStreamEvent(initialCursor(AGENT), logEvent(AGENT, 1, 1)).state;
    const end = (resumeCursor: string | null, retryAfterMs: number | null): StreamEvent => ({
      type: 'end',
      data: { reason: 'timeout', retryAfterMs, resumeCursor },
    });
    expect(applyStreamEvent(state, end('cur_resume', 1000))).toEqual({
      state: { ...state, cursor: 'cur_resume' },
      effects: [{ kind: 'end', reason: 'timeout', retryAfterMs: 1000 }],
    });
    expect(applyStreamEvent(state, end(null, null)).state.cursor).toBe(`cur_${AGENT}_1`);
  });

  it('never takes a cursor or a record from another agent', () => {
    const state = applyStreamEvent(initialCursor(AGENT), logEvent(AGENT, 1, 1)).state;
    expect(applyStreamEvent(state, logEvent('agt-b', 2, 2))).toEqual({ state, effects: [{ kind: 'ignored' }] });
    expect(applyStreamEvent(state, checkpoint(3, 'cp_b', 'agt-b'))).toEqual({ state, effects: [{ kind: 'ignored' }] });
  });
});
