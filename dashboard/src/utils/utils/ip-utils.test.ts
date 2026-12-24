import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { classifyIP, extractIP, isPrivateIP, normalizeIP, type IPClass } from './ip-utils';

// The table the Go dashboard is tested against too (server/internal/geo).
interface AddressTable {
  internalRanges: string[];
  rows: { input: string; normalized: string; class: IPClass; note: string }[];
}

const table: AddressTable = JSON.parse(
  readFileSync(fileURLToPath(new URL('../../../../api/testdata/geo/addresses.json', import.meta.url)), 'utf8'),
);

describe('the shared address table', () => {
  it('has rows', () => {
    expect(table.rows.length).toBeGreaterThan(0);
  });

  it.each(table.rows)('$input: $class ($note)', (row) => {
    const normalized = normalizeIP(row.input);
    expect(normalized ?? 'invalid').toBe(row.normalized);
    expect(extractIP(row.input)).toBe(normalized ?? '');
    expect(classifyIP(row.input, table.internalRanges)).toBe(row.class);
  });
});

describe('extractIP', () => {
  it('keeps the whole bare IPv6 address (#232, #112, #5)', () => {
    expect(extractIP('2001:db8:1:2:3:4:5:6')).toBe('2001:db8:1:2:3:4:5:6');
  });

  it('drops ports after IPv4 and bracketed IPv6 addresses', () => {
    expect(extractIP('203.0.113.7:443')).toBe('203.0.113.7');
    expect(extractIP('[2001:db8::8888]:443')).toBe('2001:db8::8888');
    expect(extractIP('2001:db8::8888')).toBe('2001:db8::8888');
  });
});

describe('isPrivateIP', () => {
  it('marks only 172.16.0.0/12 as private in the 172 range', () => {
    expect(isPrivateIP('172.16.0.1')).toBe(true);
    expect(isPrivateIP('172.31.255.255')).toBe(true);
    expect(isPrivateIP('172.15.255.255')).toBe(false);
    expect(isPrivateIP('172.32.0.0')).toBe(false);
  });

  it('agrees with the table: every class but public and invalid', () => {
    for (const row of table.rows) {
      const want = row.class !== 'public' && row.class !== 'invalid';
      expect(isPrivateIP(row.input, table.internalRanges), row.input).toBe(
        want || row.input.trim() === '' || row.input === 'localhost',
      );
    }
  });

  it('uses real prefixes, not text prefixes', () => {
    expect(isPrivateIP('febf::1')).toBe(true); // fe80::/10, which "fe80:" missed
    expect(isPrivateIP('fd12:3456::1')).toBe(true); // fc00::/7, which "fd00:" missed
    expect(isPrivateIP('100.64.0.1')).toBe(true);
    expect(isPrivateIP('10.0.0.1:8080')).toBe(true);
    expect(isPrivateIP('fe8::1')).toBe(false);
  });

  it('keeps v3 answers for an empty value and localhost', () => {
    expect(isPrivateIP('')).toBe(true);
    expect(isPrivateIP('localhost')).toBe(true);
    expect(isPrivateIP('example.test')).toBe(false);
  });

  it('takes configured internal ranges (#207, #123)', () => {
    expect(isPrivateIP('198.51.100.23')).toBe(false);
    expect(isPrivateIP('198.51.100.23', ['198.51.100.0/24'])).toBe(true);
    expect(isPrivateIP('203.0.113.9', ['203.0.113.9'])).toBe(true);
    expect(isPrivateIP('203.0.113.9', ['not a range'])).toBe(false);
  });
});
