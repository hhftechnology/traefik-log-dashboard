// The rules the forms check input against, one function per kind of value.
// Each returns what is wrong in words a person can act on, or null. They
// mirror the server's limits, so a value that passes here is not refused
// there for its shape; the server still checks everything itself.
import { parseIPPattern } from '@/utils/utils/filter-utils';

export type Problem = string | null;

const CONTROL = /\p{Cc}/u;
const LETTER_OR_NUMBER = /[\p{L}\p{N}]/u;
/** An HTTP field name (RFC 9110 token). */
const HEADER_NAME = /^[A-Za-z0-9!#$%&'*+.^_`|~-]+$/;
/** A host name, IPv4 address or bracketed IPv6 address, with an optional port. */
const HOST = /^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9_]([A-Za-z0-9_.-]*[A-Za-z0-9_])?\.?)(:[0-9]{1,5})?$/;

export const HTTP_METHODS = ['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS', 'CONNECT', 'TRACE'] as const;
export const ADDRESS_HELP = 'Enter an IPv4 or IPv6 address, or a range such as 198.51.100.0/24 or 2001:db8::/32.';

const count = (text: string): number => [...text].length;
const grouped = (n: number): string => n.toLocaleString('en-US');

/** Text that names something: needed, readable, and not too long. */
export function nameProblem(raw: string, max = 128, what = 'a name'): Problem {
  const value = raw.trim();
  if (value === '') return `Enter ${what}.`;
  if (count(value) > max) return `Use at most ${grouped(max)} characters.`;
  if (CONTROL.test(value)) return 'Remove the line breaks or hidden characters.';
  if (!LETTER_OR_NUMBER.test(value)) return 'Use at least one letter or number.';
  return null;
}

/** Optional text with a limit. */
export function textProblem(raw: string, max: number): Problem {
  const value = raw.trim();
  if (count(value) > max) return `Use at most ${grouped(max)} characters.`;
  if (CONTROL.test(value.replace(/[\r\n\t]/g, ''))) return 'Remove the hidden characters.';
  return null;
}

/** An agent's address: http or https with a host, and nothing secret in it. */
export function agentUrlProblem(raw: string): Problem {
  const value = raw.trim();
  if (value === '') return 'Enter the agent URL.';
  if (value.length > 2048) return 'Use at most 2,048 characters.';
  if (/\s/.test(value)) return 'The URL can’t contain spaces.';
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return 'Enter a full URL, such as http://traefik-agent:5000.';
  }
  if (!/^https?:\/\//i.test(value)) return 'The URL must start with http:// or https://.';
  if (!url.hostname) return 'The URL needs a host name.';
  if (url.username || url.password) return 'Put the token in the token field, not in the URL.';
  if (value.includes('#')) return 'Remove the # part from the URL.';
  if (value.includes('?')) return 'Remove the ? part from the URL.';
  return null;
}

/** A secret pasted from elsewhere: no spaces or line breaks inside it. */
export function tokenProblem(raw: string, max: number, what = 'the token'): Problem {
  const value = raw.trim();
  if (value === '') return `Enter ${what}.`;
  if (/\s/.test(value) || CONTROL.test(value)) return 'A token has no spaces or line breaks. Copy it again.';
  if (count(value) > max) return `Use at most ${grouped(max)} characters.`;
  return null;
}

/** A whole number in a range, both ends included. */
export function wholeNumberProblem(raw: string, min: number, max: number, unit = ''): Problem {
  const value = raw.trim();
  const message = `Enter a whole number${unit ? ` of ${unit}` : ''} from ${grouped(min)} to ${grouped(max)}.`;
  if (!/^[0-9]{1,15}$/.test(value)) return message;
  const n = Number(value);
  return n < min || n > max ? message : null;
}

export function usernameProblem(raw: string): Problem {
  const value = raw.trim();
  if (value === '') return 'Enter the username.';
  if (count(value) > 128) return 'Use at most 128 characters.';
  return CONTROL.test(value) ? 'Remove the line breaks or hidden characters.' : null;
}

/** A new password: long enough, and within what the server can store. */
export function newPasswordProblem(value: string, min: number): Problem {
  if (value === '') return 'Enter a new password.';
  if (count(value) < min) return `Use at least ${min} characters.`;
  if (new TextEncoder().encode(value).length > 1024) return 'This password is too long. Use at most 1,024 characters.';
  return null;
}

export function confirmProblem(confirm: string, password: string): Problem {
  if (confirm === '') return 'Enter the password again.';
  return confirm === password ? null : 'The passwords don’t match.';
}

/** The code an authenticator app shows; a space in the middle is fine. */
export function totpProblem(raw: string): Problem {
  const value = raw.replace(/\s/g, '');
  if (value === '') return 'Enter the code from your app.';
  return /^[0-9]{6}$/.test(value) ? null : 'Enter the 6 digits your app shows.';
}

export function recoveryCodeProblem(raw: string): Problem {
  const value = raw.trim();
  if (value === '') return 'Enter a recovery code.';
  return /^[A-Za-z2-7 -]{16,32}$/.test(value) ? null : 'This doesn’t look like a recovery code. Copy it as it was shown.';
}

/** Six digits, or else a recovery code. */
export function totpOrRecoveryProblem(raw: string): Problem {
  const value = raw.trim();
  if (value === '') return 'Enter a code.';
  if (!totpProblem(value) || !recoveryCodeProblem(value)) return null;
  return 'Enter the 6 digits your app shows, or one of your recovery codes.';
}

export function addressProblem(raw: string): Problem {
  if (raw.trim() === '') return 'Enter an address.';
  return parseIPPattern(raw) ? null : ADDRESS_HELP;
}

/** One address, not a range. */
export function singleAddressProblem(raw: string): Problem {
  const pattern = raw.includes('/') ? null : parseIPPattern(raw);
  return pattern ? null : 'Enter one IPv4 or IPv6 address, such as 203.0.113.7.';
}

export function statusCodeProblem(raw: string): Problem {
  if (raw.trim() === '') return 'Enter a status code.';
  return /^[1-5][0-9]{2}$/.test(raw.trim()) ? null : 'Enter a status code from 100 to 599.';
}

export function statusOrClassProblem(raw: string): Problem {
  return /^[1-5]([0-9]{2}|xx)$/i.test(raw.trim()) ? null : 'Enter a status code from 100 to 599, or a class such as 4xx.';
}

export function headerNameProblem(raw: string): Problem {
  const value = raw.trim();
  if (value === '') return 'Enter a header name.';
  if (value.length > 256) return 'Use at most 256 characters.';
  return HEADER_NAME.test(value) ? null : 'Use letters, numbers and dashes only, such as X-Custom-IP.';
}

/** The start of a request path. */
export function pathProblem(raw: string): Problem {
  const value = raw.trim();
  if (value === '') return 'Enter a path.';
  if (!value.startsWith('/')) return 'A path starts with /, such as /health.';
  if (/\s/.test(value) || CONTROL.test(value)) return 'A path can’t contain spaces. Write a space as %20.';
  return value.length > 2048 ? 'Use at most 2,048 characters.' : null;
}

/** A Traefik router or service name, such as web@docker. */
export function traefikNameProblem(raw: string, what = 'service'): Problem {
  const value = raw.trim();
  if (value === '') return `Enter a ${what} name.`;
  if (/\s/.test(value) || CONTROL.test(value)) return `A ${what} name has no spaces, such as web@docker.`;
  return count(value) > 256 ? 'Use at most 256 characters.' : null;
}

export function hostProblem(raw: string): Problem {
  const value = raw.trim();
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(value) || value.includes('/')) return 'Enter the host only, without https:// or a path.';
  if (value.length > 253) return 'Use at most 253 characters.';
  return HOST.test(value) ? null : 'Enter a host name, such as app.example.com.';
}

export function methodProblem(raw: string): Problem {
  return (HTTP_METHODS as readonly string[]).includes(raw.trim().toUpperCase())
    ? null
    : 'Enter an HTTP method, such as GET or POST.';
}

/** The longest interval the server answers for. */
export const MAX_RANGE_DAYS = 400;

export interface RangeProblems {
  from: Problem;
  to: Problem;
}

/**
 * A pair of datetime-local values. `required` asks for both ends; without it
 * an empty end is open.
 */
export function rangeProblems(
  from: string,
  to: string,
  { now, required = false, maxDays }: { now: number; required?: boolean; maxDays?: number },
): RangeProblems {
  const problems: RangeProblems = { from: null, to: null };
  const start = from === '' ? null : new Date(from).getTime();
  const end = to === '' ? null : new Date(to).getTime();
  if (start === null && required) problems.from = 'Enter a start.';
  if (end === null && required) problems.to = 'Enter an end.';
  if (start !== null && Number.isNaN(start)) problems.from = 'Enter a full date and time.';
  else if (start !== null && start > now) problems.from = 'The start is in the future.';
  if (end !== null && Number.isNaN(end)) problems.to = 'Enter a full date and time.';
  if (problems.from || problems.to || start === null || end === null) return problems;
  if (start >= end) problems.to = 'The end must be after the start.';
  else if (maxDays && end - start > maxDays * 86_400_000) problems.to = `A range can be at most ${maxDays} days.`;
  return problems;
}
