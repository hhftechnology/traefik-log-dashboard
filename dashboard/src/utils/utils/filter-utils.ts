// What the dashboard hides or keeps. One function, applyFilters, decides for
// the table, the charts and the map, so every view shows the same count.
// Client addresses are read with the shared normalization in ip-utils.ts
// (T14.3): an IPv6 address is never cut at a colon (#232).

import type { TraefikLog } from '../types';
import type { FilterSettings, FilterCondition } from '../types/filter';
import { isPrivateIP, normalizeIP } from './ip-utils';
import { requestHeader } from './log-utils';

export interface InternalNoiseRules {
  pathPrefixes: string[];
  servicePatterns: string[];
}

/** The id of the condition the map's country selection sets (#53, D#56). */
export const MAP_COUNTRY_CONDITION_ID = 'map-country';

/** What applyFilters needs from outside the records. */
export interface FilterEnvironment {
  /** ISO country code of a canonical client address, or null when not known yet. */
  countryOf?: (ip: string) => string | null;
}

function normalizeForMatch(value: string): string {
  return value.trim().toLowerCase();
}

export function isInternalNoiseLog(log: TraefikLog, rules: InternalNoiseRules): boolean {
  const requestPath = normalizeForMatch(log.RequestPath || '');
  const serviceName = normalizeForMatch(log.ServiceName || '');
  const routerName = normalizeForMatch(log.RouterName || '');

  const pathPrefixes = rules.pathPrefixes.map(normalizeForMatch).filter(Boolean);
  const servicePatterns = rules.servicePatterns.map(normalizeForMatch).filter(Boolean);

  if (pathPrefixes.some((prefix) => requestPath.startsWith(prefix))) {
    return true;
  }

  return servicePatterns.some((pattern) => serviceName.includes(pattern) || routerName.includes(pattern));
}

// ---------------------------------------------------------------------------
// Addresses and ranges

/** Canonical address, or the trimmed text when it is not an address (`unknown`). */
function canonicalAddress(raw: string | undefined | null): string {
  const text = (raw ?? '').trim();
  return normalizeIP(text) ?? text;
}

/** Bytes of a canonical address: 4 for IPv4, 16 for IPv6. */
function bytesOf(canonical: string): number[] | null {
  if (!canonical.includes(':')) {
    const parts = canonical.match(/[0-9]+/g);
    return parts && parts.length === 4 ? parts.map(Number) : null;
  }
  const [head, tail] = canonical.split('::');
  const groups = (s: string | undefined) => (s ? (s.match(/[0-9a-f]+/gi) ?? []).map((g) => parseInt(g, 16)) : []);
  const h = groups(head);
  const t = groups(tail);
  const all = tail === undefined ? h : [...h, ...new Array<number>(8 - h.length - t.length).fill(0), ...t];
  if (all.length !== 8) return null;
  return all.flatMap((g) => [g >> 8, g & 0xff]);
}

function formatBytes(bytes: number[]): string {
  if (bytes.length === 4) return bytes.join('.');
  const groups: string[] = [];
  for (let i = 0; i < 16; i += 2) groups.push(((bytes[i] << 8) | bytes[i + 1]).toString(16));
  return normalizeIP(groups.join(':')) ?? '';
}

/** An address or a CIDR range, IPv4 or IPv6. */
export interface IPPattern {
  bytes: number[];
  bits: number;
  /** The address, or the network and its length when it is a range. */
  canonical: string;
}

/**
 * Reads `203.0.113.7`, `[2001:db8::1]:443`, `198.51.100.0/24` or
 * `2001:db8::/32`. A range is stored as its network address, so
 * 198.51.100.9/24 and 198.51.100.0/24 are the same range.
 */
export function parseIPPattern(raw: string): IPPattern | null {
  const text = (raw ?? '').trim();
  const slash = text.indexOf('/');
  const hostText = slash < 0 ? text : text.slice(0, slash);
  const bitsText = slash < 0 ? undefined : text.slice(slash + 1);
  const host = normalizeIP(hostText);
  if (!host) return null;
  const bytes = bytesOf(host);
  if (!bytes) return null;
  const max = bytes.length * 8;
  let bits = max;
  if (bitsText !== undefined) {
    if (!/^(0|[1-9][0-9]{0,2})$/.test(bitsText)) return null;
    bits = Number(bitsText);
    // An IPv4-mapped IPv6 range (::ffff:198.51.100.0/120) is an IPv4 range.
    if (bytes.length === 4 && hostText.includes(':')) bits -= 96;
    if (bits < 0 || bits > max) return null;
  }
  const network = bytes.map((b, i) => {
    const keep = Math.max(0, Math.min(8, bits - i * 8));
    return b & ((0xff << (8 - keep)) & 0xff);
  });
  const canonical = bits === max ? host : `${formatBytes(network)}/${bits}`;
  return { bytes: network, bits, canonical };
}

function bytesMatch(bytes: number[] | null, pattern: IPPattern | null): boolean {
  if (!pattern || !bytes || bytes.length !== pattern.bytes.length) return false;
  const whole = pattern.bits >> 3;
  for (let i = 0; i < whole; i++) {
    if (bytes[i] !== pattern.bytes[i]) return false;
  }
  const rest = pattern.bits & 7;
  if (rest === 0) return true;
  const mask = (0xff << (8 - rest)) & 0xff;
  return (bytes[whole] & mask) === (pattern.bytes[whole] & mask);
}

/** Whether a client address (any logged form) is the pattern's address or inside its range. */
export function matchesIPPattern(address: string, pattern: IPPattern | null): boolean {
  const canonical = normalizeIP(address ?? '');
  return bytesMatch(canonical ? bytesOf(canonical) : null, pattern);
}

export function matchesAnyIPPattern(address: string, patterns: string[]): boolean {
  return patterns.some((p) => matchesIPPattern(address, parseIPPattern(p)));
}

/** The headers that may name the client, in the order the settings page gives. */
function clientHeaders(proxy: FilterSettings['proxySettings']): string[] {
  return [
    ...(proxy.enableCFHeaders ? ['CF-Connecting-IP'] : []),
    ...(proxy.enableXRealIP ? ['X-Real-IP'] : []),
    ...(proxy.enableXForwardedFor ? ['X-Forwarded-For'] : []),
    ...proxy.customHeaders,
  ];
}

/**
 * The client's address after the proxy settings: the first of the chosen
 * headers that holds an address, then the logged client host or address.
 * Traefik logs a dropped header as REDACTED and anyone can send nonsense, so
 * a value that is no address is passed over. Canonical when it is an address.
 */
export function clientIPOf(log: TraefikLog, settings: FilterSettings): string {
  for (const name of clientHeaders(settings.proxySettings)) {
    // A list, as X-Forwarded-For is: the first entry is the client.
    const address = normalizeIP(requestHeader(log, name)?.split(',')[0] ?? '');
    if (address) return address;
  }
  return canonicalAddress(log.ClientHost || log.ClientAddr);
}

/** The port of a logged client address (`a.b.c.d:p` or `[v6]:p`), or ''. */
function portOf(clientAddr: string): string {
  const m = /^\[[^\]]+\]:([0-9]{1,5})$/.exec(clientAddr) ?? /^[0-9.]+:([0-9]{1,5})$/.exec(clientAddr);
  return m ? m[1] : '';
}

/** Writes the header's client address into ClientAddr and ClientHost when the setting asks for it. */
function replaceClientIP(log: TraefikLog, settings: FilterSettings): TraefikLog {
  if (!settings.proxySettings.replaceClientIP) return log;
  const realIP = clientIPOf(log, settings);
  if (!realIP || realIP === canonicalAddress(log.ClientAddr)) return log;
  const port = portOf((log.ClientAddr || '').trim());
  const host = realIP.includes(':') ? `[${realIP}]` : realIP;
  return { ...log, ClientAddr: port ? `${host}:${port}` : realIP, ClientHost: realIP };
}

// ---------------------------------------------------------------------------
// Conditions

/** The record field a typed condition reads. */
const TYPE_FIELD: Partial<Record<FilterCondition['type'], string>> = {
  ip: 'ClientHost',
  status: 'DownstreamStatus',
  'response-time': 'Duration',
  service: 'ServiceName',
  router: 'RouterName',
  path: 'RequestPath',
  'user-agent': 'RequestUserAgent',
  country: 'country',
  'missing-route': 'RouterName',
};

export function conditionField(condition: Pick<FilterCondition, 'type' | 'field'>): string {
  return TYPE_FIELD[condition.type] ?? condition.field;
}

const STATUS_CLASS = /^[1-5]xx$/i;

/** A router or service name that means "none": empty, `-` or `Unknown`. */
function isMissingName(name: string | undefined | null): boolean {
  const n = (name ?? '').trim().toLowerCase();
  return n === '' || n === '-' || n === 'unknown';
}

/** Response time in ms; null when the record did not log one. */
function responseTimeMs(log: TraefikLog): number | null {
  const record = (log as TraefikLog & { record?: { durationMs?: number | null } }).record;
  if (record && 'durationMs' in record) return record.durationMs ?? null;
  return typeof log.Duration === 'number' ? log.Duration / 1_000_000 : null;
}

function compareText(fieldValue: string, operator: FilterCondition['operator'], value: string): boolean {
  switch (operator) {
    case 'equals':
      return fieldValue === value;
    case 'not_equals':
      return fieldValue !== value;
    case 'contains':
      return fieldValue.includes(value);
    case 'starts_with':
      return fieldValue.startsWith(value);
    case 'ends_with':
      return fieldValue.endsWith(value);
    case 'regex':
      try {
        return new RegExp(value, 'i').test(fieldValue);
      } catch {
        return false;
      }
    case 'greater_than':
      return parseFloat(fieldValue) > parseFloat(value);
    case 'less_than':
      return parseFloat(fieldValue) < parseFloat(value);
    default:
      return false;
  }
}

interface MatchContext {
  clientIP: string;
  /** Bytes of clientIP, or null when it is not an address. */
  clientBytes: number[] | null;
  env: FilterEnvironment;
  /** Address patterns parsed once per applyFilters call. */
  patterns: Map<string, IPPattern | null>;
}

function patternOf(ctx: MatchContext, value: string): IPPattern | null {
  if (!ctx.patterns.has(value)) ctx.patterns.set(value, parseIPPattern(value));
  return ctx.patterns.get(value) ?? null;
}

/** Whether a record matches a condition. A disabled condition matches nothing. */
function matchesCondition(log: TraefikLog, condition: FilterCondition, ctx: MatchContext): boolean {
  if (!condition.enabled) return false;
  const value = condition.value.trim();
  switch (condition.type) {
    case 'ip': {
      if (condition.operator === 'equals' || condition.operator === 'not_equals') {
        const inside = bytesMatch(ctx.clientBytes, patternOf(ctx, value));
        return condition.operator === 'equals' ? inside : !inside;
      }
      return compareText(ctx.clientIP.toLowerCase(), condition.operator, value.toLowerCase());
    }
    case 'status': {
      const status = Number(log.DownstreamStatus) || 0;
      if (STATUS_CLASS.test(value)) {
        const same = Math.floor(status / 100) === Number(value[0]);
        return condition.operator === 'not_equals' ? !same : same;
      }
      return compareText(String(status), condition.operator, value);
    }
    case 'response-time': {
      const ms = responseTimeMs(log);
      if (ms === null) return false;
      return compareText(String(ms), condition.operator, value);
    }
    case 'missing-route':
      return isMissingName(log.RouterName) || isMissingName(log.ServiceName);
    case 'country': {
      const code = ctx.env.countryOf?.(ctx.clientIP) ?? log.geoCountry ?? null;
      // Not known yet: neither in nor out of any country.
      if (!code) return false;
      return compareText(code.toUpperCase(), condition.operator, value.toUpperCase());
    }
    default: {
      const field = conditionField(condition);
      const fieldValue = String((log as unknown as Record<string, unknown>)[field] ?? '').toLowerCase();
      return compareText(fieldValue, condition.operator, value.toLowerCase());
    }
  }
}

/**
 * The canonical form of a condition: its mode, what it reads, the operator
 * and the normalized value. Two conditions with the same form are the same
 * filter whatever their names (#168).
 */
export function canonicalConditionKey(condition: FilterCondition): string {
  const mode = condition.mode || 'exclude';
  if (condition.type === 'missing-route') return `${mode}|missing-route`;
  const field = conditionField(condition);
  const raw = condition.value.trim();
  let value: string;
  switch (condition.type) {
    case 'ip':
      value = parseIPPattern(raw)?.canonical ?? raw.toLowerCase();
      break;
    case 'response-time':
      value = String(Number(raw));
      break;
    case 'country':
      value = raw.toUpperCase();
      break;
    default:
      // Matching ignores case, except in a regular expression's own syntax.
      value = condition.operator === 'regex' ? raw : raw.toLowerCase();
  }
  // A custom condition on a typed field is that typed condition.
  const type =
    condition.type === 'custom'
      ? (Object.entries(TYPE_FIELD).find(([t, f]) => f === field && t !== 'missing-route')?.[0] ?? 'custom')
      : condition.type;
  return `${mode}|${type}|${field}|${condition.operator}|${value}`;
}

export function isDuplicateCondition(a: FilterCondition, b: FilterCondition): boolean {
  return canonicalConditionKey(a) === canonicalConditionKey(b);
}

/** The existing condition `candidate` repeats, ignoring the one being edited. */
export function findDuplicateCondition(
  conditions: FilterCondition[],
  candidate: FilterCondition,
  ignoreId?: string,
): FilterCondition | undefined {
  const key = canonicalConditionKey(candidate);
  return conditions.find((c) => c.id !== ignoreId && canonicalConditionKey(c) === key);
}

/** Why a condition can't be used, or null when it can. */
export function validateCondition(condition: FilterCondition): string | null {
  const value = condition.value.trim();
  if (condition.type === 'missing-route') return null;
  if (value === '') return 'Enter a value.';
  if (condition.operator === 'regex') {
    try {
      new RegExp(value);
    } catch {
      return 'This pattern is not a valid regular expression.';
    }
  }
  switch (condition.type) {
    case 'ip':
      if ((condition.operator === 'equals' || condition.operator === 'not_equals') && !parseIPPattern(value)) {
        return 'Enter an IPv4 or IPv6 address, or a range such as 198.51.100.0/24 or 2001:db8::/32.';
      }
      return null;
    case 'status':
      if (STATUS_CLASS.test(value)) {
        return condition.operator === 'equals' || condition.operator === 'not_equals'
          ? null
          : 'A status class works with "is" or "is not".';
      }
      return /^[1-5][0-9]{2}$/.test(value) ? null : 'Enter a status code from 100 to 599, or a class such as 4xx.';
    case 'response-time':
      if (condition.operator !== 'greater_than' && condition.operator !== 'less_than') {
        return 'Response time works with "more than" or "less than".';
      }
      if (!/^[0-9]+(\.[0-9]+)?$/.test(value)) return 'Enter a number of milliseconds.';
      if (Number(value) > 86_400_000) return 'Enter at most 86,400,000 milliseconds, which is one day.';
      return condition.operator === 'less_than' && Number(value) === 0 ? 'No request takes less than 0 ms.' : null;
    case 'country':
      return /^[A-Za-z]{2}$/.test(value) ? null : 'Enter a two-letter country code such as DE.';
    default:
      break;
  }
  if (value.length > 500) return 'Use at most 500 characters.';
  // A part of a name or a pattern can hold more than a whole one can.
  if (condition.operator === 'regex') return null;
  if (condition.type === 'path') {
    if (/\s/.test(value)) return 'A path can’t contain spaces. Write a space as %20.';
    const whole = condition.operator !== 'contains' && condition.operator !== 'ends_with';
    return whole && !value.startsWith('/') ? 'A path starts with /, such as /health.' : null;
  }
  if ((condition.type === 'service' || condition.type === 'router') && /\s/.test(value)) {
    return `A ${condition.type} name has no spaces, such as web@docker.`;
  }
  return null;
}

export const OPERATOR_TEXT: Record<FilterCondition['operator'], string> = {
  equals: 'is',
  not_equals: 'is not',
  contains: 'contains',
  starts_with: 'starts with',
  ends_with: 'ends with',
  regex: 'matches',
  greater_than: 'more than',
  less_than: 'less than',
};

export const CONDITION_TYPE_TEXT: Record<FilterCondition['type'], string> = {
  ip: 'Client address',
  status: 'Status',
  'response-time': 'Response time',
  service: 'Service',
  router: 'Router',
  path: 'Path',
  'user-agent': 'User agent',
  country: 'Country',
  city: 'City',
  'missing-route': 'No router or service',
  custom: 'Field',
};

/** A short sentence for a chip: "Hide: Status is 4xx". */
export function describeCondition(condition: FilterCondition): string {
  const verb = condition.mode === 'include' ? 'Only' : 'Hide';
  if (condition.type === 'missing-route') return `${verb}: requests with no router or service`;
  const subject = condition.type === 'custom' ? condition.field : CONDITION_TYPE_TEXT[condition.type];
  const unit = condition.type === 'response-time' ? ' ms' : '';
  return `${verb}: ${subject} ${OPERATOR_TEXT[condition.operator]} ${condition.value.trim()}${unit}`;
}

// ---------------------------------------------------------------------------
// Applying

/** Check if user agent appears to be a bot */
function isBot(userAgent: string): boolean {
  if (!userAgent) return false;

  const botPatterns = [
    'bot', 'crawler', 'spider', 'scraper', 'curl', 'wget',
    'python-requests', 'go-http-client', 'java', 'apache-httpclient',
    'googlebot', 'bingbot', 'yandexbot', 'baiduspider', 'slackbot',
    'twitterbot', 'facebookexternalhit', 'linkedinbot', 'whatsapp'
  ];

  const lowerUA = userAgent.toLowerCase();
  return botPatterns.some(pattern => lowerUA.includes(pattern));
}

/**
 * The records every view shows. Order of checks: internal noise, address
 * lists, private and unknown addresses, missing routes, hidden services,
 * status codes, bots, paths, then the user's conditions (any "only"
 * condition must match; no "hide" condition may match).
 */
export function applyFilters(
  logs: TraefikLog[],
  settings: FilterSettings,
  internalRules: InternalNoiseRules = { pathPrefixes: [], servicePatterns: [] },
  env: FilterEnvironment = {},
): TraefikLog[] {
  const excluded = settings.excludedIPs.map(parseIPPattern).filter((p): p is IPPattern => p !== null);
  const internal = settings.internalIPRanges.map(parseIPPattern).filter((p): p is IPPattern => p !== null);
  const hiddenServices = new Set((settings.hiddenServices ?? []).map(normalizeForMatch).filter(Boolean));
  const includeFilters = settings.customConditions.filter((c) => c.enabled && c.mode === 'include');
  const excludeFilters = settings.customConditions.filter((c) => c.enabled && (!c.mode || c.mode === 'exclude'));

  const patterns = new Map<string, IPPattern | null>();
  // Records share few client addresses, so each is read once per call.
  const addressCache = new Map<string, { bytes: number[] | null; isPrivate: boolean | null }>();
  const addressInfo = (ip: string) => {
    let info = addressCache.get(ip);
    if (!info) {
      // clientIP is canonical when it is an address, so its bytes read directly.
      info = { bytes: normalizeIP(ip) === ip ? bytesOf(ip) : null, isPrivate: null };
      addressCache.set(ip, info);
    }
    return info;
  };

  const out: TraefikLog[] = [];
  for (const original of logs) {
    const log = replaceClientIP(original, settings);
    const clientIP = clientIPOf(log, settings);
    const info = addressInfo(clientIP);
    const clientBytes = info.bytes;

    if (settings.hideInternalTraffic) {
      if (isInternalNoiseLog(log, internalRules)) continue;
      if (internal.some((p) => bytesMatch(clientBytes, p))) continue;
    }
    if (excluded.some((p) => bytesMatch(clientBytes, p))) continue;
    if (settings.excludeUnknownIPs && (!clientIP || clientIP.toLowerCase() === 'unknown')) continue;
    if (settings.excludePrivateIPs) {
      info.isPrivate ??= isPrivateIP(clientIP);
      if (info.isPrivate) continue;
    }
    if (settings.excludeUnknownRoutersServices && (isMissingName(log.RouterName) || isMissingName(log.ServiceName))) continue;
    if (hiddenServices.size > 0 && hiddenServices.has(normalizeForMatch(log.ServiceName || ''))) continue;
    if (settings.excludeStatusCodes.includes(log.DownstreamStatus)) continue;
    if (settings.excludeBots && isBot(log.RequestUserAgent || '')) continue;
    if (settings.excludePaths.some((path) => log.RequestPath && log.RequestPath.includes(path))) continue;

    const ctx: MatchContext = { clientIP, clientBytes, env, patterns };
    if (includeFilters.length > 0 && !includeFilters.some((c) => matchesCondition(log, c, ctx))) continue;
    if (excludeFilters.some((c) => matchesCondition(log, c, ctx))) continue;

    out.push(log);
  }
  return out;
}

// ---------------------------------------------------------------------------
// Facets

export interface FacetValue {
  value: string;
  count: number;
}

/**
 * The most common values of what a condition type reads, from the records
 * on screen, so the builder can offer them with counts (#54, D#55).
 */
export function facetValues(
  logs: TraefikLog[],
  type: FilterCondition['type'],
  settings: FilterSettings,
  limit = 10,
  env: FilterEnvironment = {},
): FacetValue[] {
  const counts = new Map<string, number>();
  for (const log of logs) {
    let value: string | null;
    switch (type) {
      case 'ip':
        value = clientIPOf(log, settings) || null;
        break;
      case 'status':
        value = log.DownstreamStatus ? String(log.DownstreamStatus) : null;
        break;
      case 'country':
        value = env.countryOf?.(clientIPOf(log, settings)) ?? null;
        break;
      case 'path':
      case 'service':
      case 'router':
      case 'user-agent': {
        const raw = String((log as unknown as Record<string, unknown>)[TYPE_FIELD[type]!] ?? '');
        value = raw.trim() || null;
        break;
      }
      default:
        value = null;
    }
    if (value) counts.set(value, (counts.get(value) ?? 0) + 1);
  }
  return [...counts.entries()]
    .map(([value, count]) => ({ value, count }))
    .sort((a, b) => b.count - a.count || a.value.localeCompare(b.value))
    .slice(0, limit);
}

/**
 * Get a summary of active filters
 */
export function getActiveFilterSummary(settings: FilterSettings): string[] {
  const summary: string[] = [];

  if (settings.excludedIPs.length > 0) {
    summary.push(`${settings.excludedIPs.length} IPs excluded`);
  }

  if (settings.excludeUnknownIPs) {
    summary.push('Unknown IPs excluded');
  }

  if (settings.excludePrivateIPs) {
    summary.push('Private IPs excluded');
  }

  if (settings.excludeUnknownRoutersServices) {
    summary.push('Unknown routers/services excluded');
  }

  const hidden = settings.hiddenServices ?? [];
  if (hidden.length > 0) {
    summary.push(`${hidden.length} service${hidden.length === 1 ? '' : 's'} hidden`);
  }

  if (settings.excludeStatusCodes.length > 0) {
    summary.push(`${settings.excludeStatusCodes.length} status codes excluded`);
  }

  if (settings.excludeBots) {
    summary.push('Bots excluded');
  }

  if (settings.excludePaths.length > 0) {
    summary.push(`${settings.excludePaths.length} paths excluded`);
  }

  if (settings.hideInternalTraffic) {
    summary.push('Internal traffic excluded');
    if (settings.internalIPRanges.length > 0) {
      summary.push(`${settings.internalIPRanges.length} internal IP ranges`);
    }
  }

  const enabledCustom = settings.customConditions.filter(c => c.enabled).length;
  if (enabledCustom > 0) {
    summary.push(`${enabledCustom} custom conditions active`);
  }

  return summary;
}
