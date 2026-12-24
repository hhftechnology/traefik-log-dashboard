/**
 * Client address normalization and classification.
 *
 * The rules match the Go dashboard's server/internal/geo package, and both
 * are tested against api/testdata/geo/addresses.json so they cannot drift.
 */

/** What kind of address a client address is. Only `public` is looked up. */
export type IPClass =
  | 'public'
  | 'private'
  | 'loopback'
  | 'link-local'
  | 'cgnat'
  | 'ula'
  | 'internal-configured'
  | 'invalid';

/** A parsed address: 4 bytes for IPv4, 16 for IPv6. */
type Addr = number[];

const MAX_RAW_ADDRESS = 96;

function trimAscii(s: string): string {
  return s.replace(/^[ \t\r\n\v\f]+|[ \t\r\n\v\f]+$/g, '');
}

function validPort(s: string): boolean {
  return /^[0-9]{1,5}$/.test(s) && Number(s) <= 65535;
}

/** Four decimal parts, each 0 to 255 with no leading zero. */
function parseIPv4(s: string): Addr | null {
  const parts = s.split('.');
  if (parts.length !== 4) return null;
  const out: Addr = [];
  for (const p of parts) {
    if (!/^(0|[1-9][0-9]{0,2})$/.test(p)) return null;
    const n = Number(p);
    if (n > 255) return null;
    out.push(n);
  }
  return out;
}

/** Up to eight groups of 1 to 4 hex digits, one `::` at most, an optional IPv4 tail. */
function parseIPv6(s: string): Addr | null {
  const halves = s.split('::');
  if (halves.length > 2) return null;
  const groups = (half: string, last: boolean): number[] | null => {
    if (half === '') return [];
    const parts = half.split(':');
    const out: number[] = [];
    for (let i = 0; i < parts.length; i++) {
      const p = parts[i];
      if (last && i === parts.length - 1 && p.includes('.')) {
        const v4 = parseIPv4(p);
        if (!v4) return null;
        out.push((v4[0] << 8) | v4[1], (v4[2] << 8) | v4[3]);
        continue;
      }
      if (!/^[0-9a-fA-F]{1,4}$/.test(p)) return null;
      out.push(parseInt(p, 16));
    }
    return out;
  };
  const compressed = halves.length === 2;
  const head = groups(halves[0], !compressed);
  const tail = compressed ? groups(halves[1], true) : [];
  if (!head || !tail) return null;
  const n = head.length + tail.length;
  if (compressed ? n > 7 : n !== 8) return null;
  const all = [...head, ...new Array<number>(8 - n).fill(0), ...tail];
  return all.flatMap((g) => [g >> 8, g & 0xff]);
}

/** IPv4-mapped IPv6 (::ffff:a.b.c.d) as the IPv4 address. */
function unmap(a: Addr): Addr {
  if (a.length === 16 && a.slice(0, 10).every((b) => b === 0) && a[10] === 0xff && a[11] === 0xff) {
    return a.slice(12);
  }
  return a;
}

/** The canonical form: dotted IPv4, or RFC 5952 IPv6. */
function formatAddr(a: Addr): string {
  if (a.length === 4) return a.join('.');
  const g: number[] = [];
  for (let i = 0; i < 16; i += 2) g.push((a[i] << 8) | a[i + 1]);
  let bestStart = -1;
  let bestLen = 0;
  for (let i = 0; i < 8; ) {
    if (g[i] !== 0) {
      i++;
      continue;
    }
    let j = i;
    while (j < 8 && g[j] === 0) j++;
    if (j - i > bestLen && j - i >= 2) {
      bestStart = i;
      bestLen = j - i;
    }
    i = j;
  }
  const hex = (xs: number[]) => xs.map((x) => x.toString(16)).join(':');
  if (bestStart < 0) return hex(g);
  return `${hex(g.slice(0, bestStart))}::${hex(g.slice(bestStart + bestLen))}`;
}

/**
 * Reads a client address as Traefik logs it: a bare IPv4 or IPv6 address,
 * an IPv4 address with a port, or a bracketed IPv6 address with or without
 * a port. A bare IPv6 address is never cut at its last colon (#232).
 * Surrounding spaces and an IPv6 zone are dropped, and an IPv4-mapped IPv6
 * address becomes the IPv4 address.
 */
function parseClientAddress(raw: string): Addr | null {
  const s = trimAscii(raw ?? '');
  if (s === '' || s.length > MAX_RAW_ADDRESS) return null;
  let host = s;
  if (s.startsWith('[')) {
    const end = s.indexOf(']');
    if (end < 0) return null;
    host = s.slice(1, end);
    const rest = s.slice(end + 1);
    if (rest !== '' && (rest[0] !== ':' || !validPort(rest.slice(1)))) return null;
    if (!host.includes(':')) return null; // only IPv6 is bracketed
  } else if (s.split(':').length === 2) {
    // One colon can only be an IPv4 address and its port.
    const [h, port] = s.split(':');
    if (!validPort(port)) return null;
    host = h;
  }
  const zone = host.indexOf('%');
  if (zone >= 0) {
    if (!host.slice(0, zone).includes(':') || !/^[0-9A-Za-z._-]{1,32}$/.test(host.slice(zone + 1))) return null;
    host = host.slice(0, zone);
  }
  const addr = host.includes(':') ? parseIPv6(host) : parseIPv4(host);
  return addr ? unmap(addr) : null;
}

/** The canonical form of a client address, or null when it is not one. */
export function normalizeIP(raw: string): string | null {
  const a = parseClientAddress(raw);
  return a ? formatAddr(a) : null;
}

interface Prefix {
  addr: Addr;
  bits: number;
}

/** A prefix such as 198.51.100.0/24, or a single address as /32 or /128. */
function parsePrefix(s: string): Prefix | null {
  const [host, bitsText, extra] = s.trim().split('/');
  if (extra !== undefined || host.includes('%')) return null;
  let addr = host.includes(':') ? parseIPv6(host) : parseIPv4(host);
  if (!addr) return null;
  const max = addr.length * 8;
  let bits = max;
  if (bitsText !== undefined) {
    if (!/^(0|[1-9][0-9]{0,2})$/.test(bitsText)) return null;
    bits = Number(bitsText);
    if (bits > max) return null;
  }
  const mapped = unmap(addr);
  if (mapped.length === 4 && addr.length === 16 && bits >= 96) {
    addr = mapped;
    bits -= 96;
  }
  return { addr, bits };
}

function inPrefix(a: Addr, p: Prefix): boolean {
  if (a.length !== p.addr.length) return false;
  for (let bit = 0; bit < p.bits; bit++) {
    const byte = bit >> 3;
    const mask = 0x80 >> (bit & 7);
    if ((a[byte] & mask) !== (p.addr[byte] & mask)) return false;
  }
  return true;
}

const FIXED: { class: IPClass; prefix: Prefix }[] = (
  [
    ['loopback', '127.0.0.0/8'],
    ['loopback', '::1/128'],
    ['link-local', '169.254.0.0/16'],
    ['link-local', 'fe80::/10'],
    ['cgnat', '100.64.0.0/10'],
    ['ula', 'fc00::/7'],
    ['private', '10.0.0.0/8'],
    ['private', '172.16.0.0/12'],
    ['private', '192.168.0.0/16'],
    ['private', '0.0.0.0/32'],
    ['private', '::/128'],
    ['private', '224.0.0.0/4'],
    ['private', 'ff00::/8'],
  ] as const
).map(([c, p]) => ({ class: c, prefix: parsePrefix(p)! }));

/**
 * What kind of address `raw` is. Fixed ranges come first, so a configured
 * range never makes a private address public; `internalRanges` are extra
 * prefixes kept off every lookup (#207). Unspecified and multicast
 * addresses count as private.
 */
export function classifyIP(raw: string, internalRanges: string[] = []): IPClass {
  const a = parseClientAddress(raw);
  if (!a) return 'invalid';
  for (const f of FIXED) {
    if (inPrefix(a, f.prefix)) return f.class;
  }
  for (const r of internalRanges) {
    const p = parsePrefix(r);
    if (p && inPrefix(a, p)) return 'internal-configured';
  }
  return 'public';
}

/**
 * Whether an address has no location and is never looked up: every class
 * but `public` and `invalid`. An empty value and `localhost` count as
 * private, as in v3; other text that is not an address does not.
 */
export function isPrivateIP(ip: string, internalRanges: string[] = []): boolean {
  const s = trimAscii(ip ?? '');
  if (s === '' || s.toLowerCase() === 'localhost') return true;
  const c = classifyIP(s, internalRanges);
  return c !== 'public' && c !== 'invalid';
}

/**
 * Check if an IPv4 address matches a CIDR range or exact IP
 */
export function matchesIPRange(ip: string, range: string): boolean {
  if (!ip || !range) return false;

  // Exact match
  if (ip === range) return true;

  // CIDR match (IPv4 only)
  if (range.includes('/')) {
    const [subnet, prefixStr] = range.split('/');
    const prefix = parseInt(prefixStr, 10);
    if (!Number.isFinite(prefix) || prefix < 0 || prefix > 32) return false;

    const ipNum = ipToNumber(ip);
    const subnetNum = ipToNumber(subnet);
    if (ipNum === null || subnetNum === null) return false;

    const mask = prefix === 0 ? 0 : (~0 << (32 - prefix)) >>> 0;
    return (ipNum & mask) === (subnetNum & mask);
  }

  return false;
}

function ipToNumber(ip: string): number | null {
  const parts = ip.split('.');
  if (parts.length !== 4) return null;
  let num = 0;
  for (const part of parts) {
    const octet = parseInt(part, 10);
    if (!Number.isFinite(octet) || octet < 0 || octet > 255) return null;
    num = (num << 8) + octet;
  }
  return num >>> 0;
}

/**
 * Check if an IP matches any entry in a list of CIDR ranges or exact IPs
 */
export function matchesAnyIPRange(ip: string, ranges: string[]): boolean {
  return ranges.some((range) => matchesIPRange(ip, range.trim()));
}

/**
 * Extract the IP address from a client address field, in its canonical
 * form; '' when the field holds no address (a host name, `unknown`).
 */
export function extractIP(clientAddr: string): string {
  return normalizeIP(clientAddr) ?? '';
}
