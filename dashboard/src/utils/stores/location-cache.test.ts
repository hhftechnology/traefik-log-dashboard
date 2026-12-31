// The location cache behind the country and city columns (#97): one lookup
// per address, at most 100 a call, nothing asked twice, cleared on sign-out.
import { describe, expect, it, vi } from 'vitest';
import { clientAddressOf, createLocationCache } from './location-cache';

const place = (address: string) => ({ address, kind: 'public' as const, countryCode: 'FR', city: null, latitude: null, longitude: null });

describe('clientAddressOf', () => {
  it('takes the first address of a forwarded list, without a port or brackets', () => {
    expect(clientAddressOf('203.0.113.10, 198.51.100.7')).toBe('203.0.113.10');
    expect(clientAddressOf(null, '203.0.113.10:51234')).toBe('203.0.113.10');
    expect(clientAddressOf(null, '[2001:db8::1]:443')).toBe('2001:db8::1');
    expect(clientAddressOf('2001:db8::1')).toBe('2001:db8::1');
  });

  it('gives null for anything that is not an address', () => {
    expect(clientAddressOf('')).toBeNull();
    expect(clientAddressOf(null, null)).toBeNull();
    expect(clientAddressOf('client.example.com')).toBeNull();
  });
});

describe('location cache', () => {
  it('asks once per address, in batches of at most 100', async () => {
    const lookup = vi.fn(async (addresses: string[]) => addresses.map(place));
    const cache = createLocationCache({ lookup });
    const addresses = Array.from({ length: 150 }, (_, i) => `198.51.100.${i}`).concat(Array.from({ length: 100 }, (_, i) => `203.0.113.${i}`));
    await cache.ensure(addresses);
    await cache.ensure(addresses);
    expect(lookup.mock.calls.map(([batch]) => batch.length)).toEqual([100, 100, 50]);
    expect(cache.get('203.0.113.5')).toEqual({ kind: 'public', countryCode: 'FR', city: null });
  });

  it('leaves an address unknown after a failed lookup and does not ask again', async () => {
    const lookup = vi.fn(async () => {
      throw new Error('unreachable');
    });
    const cache = createLocationCache({ lookup });
    await cache.ensure(['203.0.113.1']);
    await cache.ensure(['203.0.113.1']);
    expect(lookup).toHaveBeenCalledTimes(1);
    expect(cache.get('203.0.113.1')).toBeUndefined();
  });

  it('clear forgets every place and lets addresses be asked again', async () => {
    const lookup = vi.fn(async (addresses: string[]) => addresses.map(place));
    const cache = createLocationCache({ lookup });
    await cache.ensure(['203.0.113.1']);
    cache.clear();
    expect(cache.get('203.0.113.1')).toBeUndefined();
    await cache.ensure(['203.0.113.1']);
    expect(lookup).toHaveBeenCalledTimes(2);
  });
});
