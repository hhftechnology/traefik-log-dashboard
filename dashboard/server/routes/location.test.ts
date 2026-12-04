import { describe, expect, it } from 'vitest';
import {
  createProviderState,
  getCacheTTLForLocation,
  isPrivateIPAddress,
  isProviderInCooldown,
  markProviderFailure,
  markProviderSuccess,
  normalizeIPAddress,
  parseProviderBaseURLs,
  parseProviderPayload,
} from './location';

describe('normalizeIPAddress', () => {
  it('normalizes raw IPv4 values', () => {
    expect(normalizeIPAddress('8.8.8.8')).toBe('8.8.8.8');
    expect(normalizeIPAddress(' 1.1.1.1 ')).toBe('1.1.1.1');
  });

  it('normalizes IPv4 with port', () => {
    expect(normalizeIPAddress('8.8.8.8:443')).toBe('8.8.8.8');
  });

  it('normalizes bracketed IPv6 with and without port', () => {
    expect(normalizeIPAddress('[2001:4860:4860::8888]')).toBe('2001:4860:4860::8888');
    expect(normalizeIPAddress('[2001:4860:4860::8888]:443')).toBe('2001:4860:4860::8888');
  });

  it('returns null for invalid values', () => {
    expect(normalizeIPAddress('')).toBeNull();
    expect(normalizeIPAddress('not-an-ip')).toBeNull();
    expect(normalizeIPAddress('999.999.999.999')).toBeNull();
  });
});

describe('isPrivateIPAddress', () => {
  it('detects private IPv4 ranges', () => {
    expect(isPrivateIPAddress('10.0.0.1')).toBe(true);
    expect(isPrivateIPAddress('172.16.5.8')).toBe(true);
    expect(isPrivateIPAddress('172.31.255.255')).toBe(true);
    expect(isPrivateIPAddress('192.168.1.1')).toBe(true);
    expect(isPrivateIPAddress('127.0.0.1')).toBe(true);
    expect(isPrivateIPAddress('169.254.10.12')).toBe(true);
  });

  it('detects private IPv6 ranges', () => {
    expect(isPrivateIPAddress('::1')).toBe(true);
    expect(isPrivateIPAddress('fc00::1')).toBe(true);
    expect(isPrivateIPAddress('fd12:3456:789a:1::1')).toBe(true);
    expect(isPrivateIPAddress('fe80::1')).toBe(true);
  });

  it('returns false for public IP addresses', () => {
    expect(isPrivateIPAddress('8.8.8.8')).toBe(false);
    expect(isPrivateIPAddress('1.1.1.1')).toBe(false);
    expect(isPrivateIPAddress('2001:4860:4860::8888')).toBe(false);
  });
});

describe('parseProviderBaseURLs', () => {
  it('uses GEOIP_PROVIDER_URLS when provided and preserves order', () => {
    const parsed = parseProviderBaseURLs({
      providerURLsValue: ' https://one.example ,https://two.example/ ',
      providerBaseURLValue: 'https://legacy.example',
      fallback: 'https://fallback.example',
    });

    expect(parsed).toEqual(['https://one.example', 'https://two.example']);
  });

  it('falls back to legacy provider env when provider list is missing', () => {
    const parsed = parseProviderBaseURLs({
      providerBaseURLValue: 'https://legacy.example/',
      fallback: 'https://fallback.example',
    });

    expect(parsed).toEqual(['https://legacy.example']);
  });
});

describe('parseProviderPayload', () => {
  // Answer from https://api.internetdata.io/8.8.8.8
  const internetDataAnswer = {
    ip: '8.8.8.8',
    is_bogon: false,
    is_tor: false,
    is_relay: false,
    is_anycast: true,
    location: {
      continent: 'NA',
      continent_name: 'North America',
      country: 'US',
      country_name: 'United States',
      timezone: 'America/Los_Angeles',
      currency_code: 'USD',
      currency_name: 'Dollar',
      currency_symbol: '$',
      flag_emoji: '\u{1F1FA}\u{1F1F8}',
      flag_unicode: 'U+1F1FA U+1F1F8',
    },
    tor: {},
    relay: {},
    asn: {
      asn: 15169,
      name: 'Google LLC',
      domain: 'google.com',
      prefix: '8.8.8.0/24',
      country: 'US',
      rpki_status: 'valid',
    },
    hostname: 'dns.google',
  };

  it('reads the country from an InternetData answer', () => {
    expect(parseProviderPayload(internetDataAnswer, '8.8.8.8')).toEqual({
      ipAddress: '8.8.8.8',
      country: 'US',
      city: undefined,
      latitude: undefined,
      longitude: undefined,
    });
  });

  it('reads city and coordinates from an InternetData answer when present', () => {
    const parsed = parseProviderPayload({
      ...internetDataAnswer,
      location: {
        ...internetDataAnswer.location,
        city: 'Mountain View',
        latitude: 37.386,
        longitude: -122.0838,
      },
    }, '8.8.8.8');

    expect(parsed).toEqual({
      ipAddress: '8.8.8.8',
      country: 'US',
      city: 'Mountain View',
      latitude: 37.386,
      longitude: -122.0838,
    });
  });

  it('treats an empty InternetData location (a bogon) as unknown', () => {
    const bogonAnswer = {
      ip: '100.64.0.1',
      is_bogon: true,
      location: { continent: '', continent_name: '', country: '', country_name: '', timezone: '' },
    };

    expect(parseProviderPayload(bogonAnswer, '100.64.0.1').country).toBe('Unknown');
  });

  it('keeps reading ipwho.is and ip-api field names', () => {
    expect(parseProviderPayload({
      success: true,
      country: 'United States',
      country_code: 'US',
      city: 'Mountain View',
      latitude: 37.4,
      longitude: -122.1,
    }, '8.8.8.8')).toEqual({
      ipAddress: '8.8.8.8',
      country: 'US',
      city: 'Mountain View',
      latitude: 37.4,
      longitude: -122.1,
    });

    expect(parseProviderPayload({
      status: 'success',
      country: 'United States',
      countryCode: 'US',
      city: 'Ashburn',
      lat: 39.03,
      lon: -77.5,
    }, '8.8.4.4')).toEqual({
      ipAddress: '8.8.4.4',
      country: 'US',
      city: 'Ashburn',
      latitude: 39.03,
      longitude: -77.5,
    });

    expect(parseProviderPayload({ status: 'fail' }, '8.8.8.8').country).toBe('Unknown');
  });
});

describe('getCacheTTLForLocation', () => {
  it('assigns shorter ttl for unknown countries', () => {
    const unknownTTL = getCacheTTLForLocation({
      ipAddress: '8.8.8.8',
      country: 'Unknown',
    });

    const successTTL = getCacheTTLForLocation({
      ipAddress: '8.8.8.8',
      country: 'US',
      city: 'Mountain View',
    });

    expect(unknownTTL).toBeLessThan(successTTL);
  });
});

describe('provider circuit state', () => {
  it('enters cooldown after repeated provider failures', () => {
    const provider = createProviderState('https://ipwho.is');
    const now = Date.now();

    markProviderFailure(provider, { statusCode: 403, reason: 'HTTP 403', now });
    expect(isProviderInCooldown(provider, now)).toBe(false);

    markProviderFailure(provider, { statusCode: 403, reason: 'HTTP 403', now });
    expect(isProviderInCooldown(provider, now)).toBe(true);
  });

  it('clears cooldown and failure streak after success', () => {
    const provider = createProviderState('https://ipwho.is');
    const now = Date.now();

    markProviderFailure(provider, { statusCode: 429, reason: 'HTTP 429', now });
    markProviderFailure(provider, { statusCode: 429, reason: 'HTTP 429', now });
    expect(isProviderInCooldown(provider, now)).toBe(true);

    markProviderSuccess(provider);
    expect(provider.consecutiveFailures).toBe(0);
    expect(isProviderInCooldown(provider, Date.now())).toBe(false);
  });
});
