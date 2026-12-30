// The client side of GET /agents/{agentId}/logs/stream (api/openapi.yaml,
// streamAgentLogs): a server-sent event stream of typed v1 events.
//
// fetch, not EventSource: EventSource reconnects on its own, with no way to
// stop it reusing a cursor or to see the JSON error the server sends before
// a stream opens. Here every connection is opened by followLogStream, which
// sends the agent's own cursor as Last-Event-ID and stops when its signal is
// aborted, so a caller holds at most one connection per call.
import { api, ApiError, apiUrl, type Schemas } from './client';

export type LogEvent = Schemas['LogEvent'];
export type LogRecord = LogEvent['record'];
export type CheckpointEvent = Schemas['CheckpointEvent'];
export type GapEvent = Schemas['GapEvent'];
export type EndEvent = Schemas['EndEvent'];
export type StreamErrorEvent = Schemas['StreamErrorEvent'];

export type StreamEvent =
  | { type: 'log'; id: string | null; data: LogEvent }
  | { type: 'checkpoint'; id: string | null; data: CheckpointEvent }
  | { type: 'gap'; data: GapEvent }
  | { type: 'end'; data: EndEvent }
  | { type: 'error'; data: StreamErrorEvent };

export interface SseFrame {
  event: string;
  id: string | null;
  data: string;
}

/**
 * Splits text/event-stream text into frames. Chunks may end anywhere, even
 * between \r and \n; comment lines (": ping") are skipped.
 */
export function createSseParser(onFrame: (frame: SseFrame) => void) {
  let buffer = '';
  let event = '';
  let id: string | null = null;
  let data: string[] = [];

  const line = (text: string) => {
    if (text === '') {
      if (data.length > 0) onFrame({ event: event || 'message', id, data: data.join('\n') });
      event = '';
      id = null;
      data = [];
      return;
    }
    if (text.startsWith(':')) return;
    const colon = text.indexOf(':');
    const field = colon === -1 ? text : text.slice(0, colon);
    let value = colon === -1 ? '' : text.slice(colon + 1);
    if (value.startsWith(' ')) value = value.slice(1);
    if (field === 'event') event = value;
    else if (field === 'data') data.push(value);
    else if (field === 'id' && !value.includes('\0')) id = value;
  };

  return {
    push(chunk: string) {
      buffer += chunk;
      for (;;) {
        const at = buffer.search(/[\r\n]/);
        if (at === -1) return;
        // A \r at the very end may be the first half of \r\n.
        if (buffer[at] === '\r' && at === buffer.length - 1) return;
        const width = buffer[at] === '\r' && buffer[at + 1] === '\n' ? 2 : 1;
        line(buffer.slice(0, at));
        buffer = buffer.slice(at + width);
      }
    },
  };
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);
const isInt = (v: unknown, min: number) => typeof v === 'number' && Number.isInteger(v) && v >= min;

/**
 * Turns one frame into a typed event, or null when the frame is not one of
 * the contract's events or misses a field the client relies on.
 */
export function parseStreamEvent(frame: SseFrame): StreamEvent | null {
  let body: unknown;
  try {
    body = JSON.parse(frame.data);
  } catch {
    return null;
  }
  if (!isObject(body)) return null;
  switch (frame.event) {
    case 'log':
      if (!isInt(body.seq, 1) || typeof body.agentId !== 'string' || !isObject(body.record) || !isObject(body.source)) return null;
      return { type: 'log', id: frame.id, data: body as unknown as LogEvent };
    case 'checkpoint':
      if (!isInt(body.seq, 0) || typeof body.cursor !== 'string' || typeof body.agentId !== 'string') return null;
      return { type: 'checkpoint', id: frame.id, data: body as unknown as CheckpointEvent };
    case 'gap':
      if (typeof body.reason !== 'string' || !isInt(body.afterSeq, 0)) return null;
      return { type: 'gap', data: body as unknown as GapEvent };
    case 'end':
      if (typeof body.reason !== 'string') return null;
      return { type: 'end', data: body as unknown as EndEvent };
    case 'error':
      if (typeof body.error !== 'string') return null;
      return { type: 'error', data: body as unknown as StreamErrorEvent };
    default:
      return null;
  }
}

export type StreamStatus =
  | { state: 'connecting' }
  | { state: 'open' }
  | { state: 'retrying'; delayMs: number; error: ApiError | null }
  | { state: 'stopped'; error: ApiError | null; reason: EndEvent['reason'] | null };

export interface FollowOptions {
  agentId: string;
  /** The agent's latest cursor, read again before every connection. */
  cursor: () => string | null;
  /**
   * How many recent records to ask for when there is no cursor to resume
   * from (or it expired), read again before every connection; none when left out.
   */
  tail?: () => number;
  /** Forgets the agent's cursor after the server refused it. */
  dropCursor: () => void;
  onEvent: (event: StreamEvent) => void;
  onStatus: (status: StreamStatus) => void;
  signal: AbortSignal;
  fetchImpl?: typeof fetch;
  sleep?: (ms: number, signal: AbortSignal) => Promise<void>;
}

/** The most recent records one stream may ask for (StreamTailQuery). */
export const MAX_TAIL = 5000;

/** Waits after the nth failure in a row: 1 s, 2 s, 4 s … up to 30 s. */
export function backoffMs(failures: number): number {
  return Math.min(30_000, 1_000 * 2 ** Math.max(0, failures - 1));
}

function defaultSleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) return resolve();
    const done = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    signal.addEventListener('abort', done);
  });
}

async function errorOf(response: Response): Promise<ApiError> {
  try {
    return new ApiError(response.status, (await response.json()) as Partial<Schemas['Error']>);
  } catch {
    return new ApiError(response.status, null);
  }
}

/**
 * Follows one agent's stream until the signal is aborted or the server says
 * not to come back (end without retryAfterMs, 401, 403, 404). A connection
 * that breaks after events were read is resumed at once; one that fails
 * again and again waits longer each time.
 */
export async function followLogStream(options: FollowOptions): Promise<void> {
  const { agentId, signal, onEvent, onStatus } = options;
  const fetchImpl = options.fetchImpl ?? fetch;
  const sleep = options.sleep ?? defaultSleep;
  const base = apiUrl(`/agents/${encodeURIComponent(agentId)}/logs/stream`);
  let failures = 0;
  let cursorRefused = false;

  while (!signal.aborted) {
    onStatus({ state: 'connecting' });
    const cursor = options.cursor();
    const tail = Math.min(MAX_TAIL, options.tail?.() ?? 0);
    const url = tail > 0 ? `${base}?tail=${tail}` : base;
    let response: Response | null = null;
    let error: ApiError | null = null;
    try {
      response = await fetchImpl(url, {
        method: 'GET',
        credentials: 'same-origin',
        cache: 'no-store',
        headers: cursor ? { Accept: 'text/event-stream', 'Last-Event-ID': cursor } : { Accept: 'text/event-stream' },
        signal,
      });
    } catch {
      if (signal.aborted) return;
      error = new ApiError(0, { message: 'The dashboard server could not be reached.' });
    }

    if (response && !response.ok) {
      error = await errorOf(response);
      if (error.code === 'cursor_invalid' && cursor && !cursorRefused) {
        // Never a cursor of another agent: drop it and start afresh.
        cursorRefused = true;
        options.dropCursor();
        continue;
      }
      if (error.status === 401) void api('GET', '/sessions/current').catch(() => undefined);
      if (error.status === 401 || error.status === 403 || error.status === 404) {
        onStatus({ state: 'stopped', error, reason: null });
        return;
      }
    }

    // Set from inside the parser's callback, so kept in an object TypeScript
    // does not narrow.
    const read = { events: 0, end: null as EndEvent | null };
    if (response?.ok && response.body) {
      onStatus({ state: 'open' });
      const reader = response.body.getReader();
      const decoder = new TextDecoder();
      const parser = createSseParser((frame) => {
        if (read.end) return;
        const event = parseStreamEvent(frame);
        if (!event) return;
        read.events += 1;
        if (event.type === 'end') read.end = event.data;
        onEvent(event);
      });
      try {
        for (;;) {
          const { done, value } = await reader.read();
          if (done || signal.aborted) break;
          parser.push(decoder.decode(value, { stream: true }));
          if (read.end) break;
        }
      } catch {
        // A broken connection: resumed below unless the signal ended it.
      } finally {
        void reader.cancel().catch(() => undefined);
      }
      if (signal.aborted) return;
    }

    const ended = read.end;
    if (ended) {
      if (ended.retryAfterMs === null) {
        onStatus({ state: 'stopped', error: null, reason: ended.reason });
        return;
      }
      failures = 0;
      cursorRefused = false;
      onStatus({ state: 'retrying', delayMs: ended.retryAfterMs, error: null });
      await sleep(ended.retryAfterMs, signal);
      continue;
    }
    if (read.events > 0) {
      failures = 0;
      cursorRefused = false;
      continue;
    }
    failures += 1;
    const delayMs = backoffMs(failures);
    onStatus({ state: 'retrying', delayMs, error });
    await sleep(delayMs, signal);
  }
}
