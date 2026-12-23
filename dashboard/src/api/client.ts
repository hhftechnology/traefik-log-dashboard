// Typed calls to the dashboard's v1 API (api/openapi.yaml), on the same origin
// and under the base path. The session lives in an HTTP-only cookie the
// server sets; the client never sees or stores a session secret.
//
// Every non-2xx answer becomes an ApiError with the contract's error code.
// A 401 from an authenticated call is reported once to the session store
// (onUnauthorized), which clears client state and sends the user to sign-in.
import type { components } from './schema';
import { basePath } from '@/utils/base-path';

export type Schemas = components['schemas'];
export type Session = Schemas['Session'];
export type SessionUser = Schemas['SessionUser'];
export type ApiToken = Schemas['ApiToken'];
export type ApiTokenCreated = Schemas['ApiTokenCreated'];
export type TotpStatus = Schemas['TotpStatus'];
export type TotpEnrollment = Schemas['TotpEnrollment'];
export type AuthMethods = Schemas['AuthMethods'];
export type SignInChallenge = Schemas['SignInChallenge'];

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly requestId: string | null;
  readonly details: Record<string, unknown> | null;

  constructor(status: number, body: Partial<Schemas['Error']> | null) {
    super(body?.message || `Request failed with status ${status}`);
    this.name = 'ApiError';
    this.status = status;
    this.code = (body?.error as string | undefined) ?? (status === 0 ? 'network_error' : 'unknown_error');
    this.requestId = body?.requestId ?? null;
    this.details = (body?.details as Record<string, unknown> | undefined) ?? null;
  }

  /** The field a 400/422 answer names, if any. */
  get field(): string | null {
    const field = this.details?.field;
    return typeof field === 'string' ? field : null;
  }
}

type UnauthorizedHandler = (error: ApiError) => void;
let unauthorizedHandler: UnauthorizedHandler | null = null;

/** The session store registers here; only the latest handler is kept. */
export function onUnauthorized(handler: UnauthorizedHandler | null): void {
  unauthorizedHandler = handler;
}

export function apiUrl(path: string): string {
  return `${basePath()}/api/v1${path}`;
}

export interface RequestOptions {
  signal?: AbortSignal;
  /**
   * Public calls (sign-in, setup, second factor) answer 401 for a wrong
   * password or code; that is not a lost session, so it must not sign the
   * user out.
   */
  public?: boolean;
}

export async function api<T>(
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
  path: string,
  body?: unknown,
  options: RequestOptions = {},
): Promise<T> {
  let response: Response;
  try {
    response = await fetch(apiUrl(path), {
      method,
      credentials: 'same-origin',
      headers: body === undefined ? { Accept: 'application/json' } : { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: options.signal,
    });
  } catch (error) {
    if (error instanceof DOMException && error.name === 'AbortError') throw error;
    throw new ApiError(0, { message: 'The dashboard server could not be reached.' });
  }

  if (response.ok) {
    if (response.status === 204) return undefined as T;
    const text = await response.text();
    return (text ? JSON.parse(text) : undefined) as T;
  }

  let errorBody: Partial<Schemas['Error']> | null = null;
  try {
    errorBody = (await response.json()) as Partial<Schemas['Error']>;
  } catch {
    errorBody = null;
  }
  const error = new ApiError(response.status, errorBody);
  if (response.status === 401 && !options.public) unauthorizedHandler?.(error);
  return Promise.reject(error);
}

/** Plain-language text for an error, never a stack trace or raw body. */
export function errorText(error: unknown, fallback = 'Something went wrong. Try again.'): string {
  if (error instanceof ApiError) {
    if (error.status === 0) return 'The dashboard server could not be reached. Check your connection and try again.';
    if (error.status === 429) return 'Too many attempts. Wait a moment and try again.';
    if (error.status >= 500) return 'The dashboard server had a problem. Try again in a moment.';
    return error.message || fallback;
  }
  return fallback;
}
