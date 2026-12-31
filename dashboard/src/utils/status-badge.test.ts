import { describe, expect, it } from 'vitest';
import { httpMethodHue, httpStatusHue, httpStatusTone, TONE_HUE, usageHue, variantHue } from './status-badge';

describe('status badge hues', () => {
  it.each([
    [100, 'neutral'],
    [199, 'neutral'],
    [200, 'green'],
    [204, 'green'],
    [299, 'green'],
    [301, 'blue'],
    [399, 'blue'],
    [404, 'amber'],
    [499, 'amber'],
    [500, 'red'],
    [599, 'red'],
    [600, 'neutral'],
    [0, 'neutral'],
    [Number.NaN, 'neutral'],
  ])('maps HTTP status %s to %s', (status, hue) => {
    expect(httpStatusHue(status)).toBe(hue);
  });

  it('keeps the status tone and its hue in step', () => {
    for (const status of [101, 200, 302, 418, 503]) {
      expect(httpStatusHue(status)).toBe(TONE_HUE[httpStatusTone(status)]);
    }
  });

  it.each([
    ['GET', 'blue'],
    ['get', 'blue'],
    ['POST', 'emerald'],
    ['PUT', 'amber'],
    ['PATCH', 'violet'],
    ['DELETE', 'red'],
    ['HEAD', 'neutral'],
    ['', 'neutral'],
    [undefined, 'neutral'],
  ])('maps HTTP method %s to %s', (method, hue) => {
    expect(httpMethodHue(method)).toBe(hue);
  });

  it.each([
    [0, 'green'],
    [49.9, 'green'],
    [50, 'amber'],
    [74.9, 'amber'],
    [75, 'red'],
    [100, 'red'],
  ])('maps usage %s%% to %s', (percentage, hue) => {
    expect(usageHue(percentage)).toBe(hue);
  });

  it('gives every tone a distinct hue', () => {
    expect(new Set(Object.values(TONE_HUE)).size).toBe(Object.keys(TONE_HUE).length);
  });
});

describe('legacy variant hues', () => {
  it.each([
    ['default', 'blue'],
    ['info', 'blue'],
    ['secondary', 'neutral'],
    ['outline', 'neutral'],
    ['success', 'green'],
    ['warning', 'amber'],
    ['destructive', 'red'],
  ] as const)('maps %s to %s', (variant, hue) => {
    expect(variantHue(variant)).toBe(hue);
  });
});
