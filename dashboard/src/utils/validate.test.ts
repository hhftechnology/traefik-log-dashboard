import { describe, expect, it } from 'vitest';
import * as v from './validate';

/** Each value with what should be said about it; null for nothing. */
function table(check: (raw: string) => v.Problem, rows: [string, RegExp | null][]) {
  it.each(rows)('%j', (raw, message) => {
    if (message) expect(check(raw)).toMatch(message);
    else expect(check(raw)).toBeNull();
  });
}

describe('nameProblem', () => {
  table((raw) => v.nameProblem(raw, 10), [
    ['edge 01', null],
    ['Zürich', null],
    ['  ', /Enter a name/],
    ['---', /letter or number/],
    ['a\u0000b', /hidden characters/],
    ['01234567890', /at most 10/],
  ]);
});

describe('textProblem', () => {
  table((raw) => v.textProblem(raw, 5), [['', null], ['a\nb', null], ['123456', /at most 5/], ['a\u0007', /hidden/]]);
});

describe('agentUrlProblem', () => {
  table(v.agentUrlProblem, [
    ['http://traefik-agent:5000', null],
    ['https://agent-01.example.test/base', null],
    [' http://[2001:db8::1]:5000 ', null],
    ['', /Enter the agent URL/],
    ['traefik-agent', /full URL/],
    ['traefik-agent:5000', /must start with/],
    ['http:traefik-agent', /must start with/],
    ['ftp://agent.example.test', /must start with/],
    ['http://user:secret@agent.example.test', /token field/],
    ['http://agent.example.test/?token=x', /\? part/],
    ['http://agent.example.test/#x', /# part/],
    ['http://agent example.test', /spaces/],
    ['http://agent.example.test:99999', /full URL/],
    [`http://${'a'.repeat(2050)}`, /2,048/],
  ]);
});

describe('tokenProblem', () => {
  table((raw) => v.tokenProblem(raw, 8), [['abc', null], [' abc\n', null], ['', /Enter the token/], ['a b', /no spaces/], ['123456789', /at most 8/]]);
});

describe('wholeNumberProblem', () => {
  table((raw) => v.wholeNumberProblem(raw, 1, 365, 'days'), [
    ['1', null],
    ['365', null],
    ...['', '0', '366', '1.5', '-1', '1e2', 'ten', '9'.repeat(30)].map((raw): [string, RegExp] => [raw, /whole number of days from 1 to 365/]),
  ]);
});

describe('accounts', () => {
  table(v.usernameProblem, [['admin', null], [' ', /Enter the username/], ['a'.repeat(129), /at most 128/], ['a\tb', /hidden/]]);
  table((raw) => v.newPasswordProblem(raw, 8), [['12345678', null], ['', /new password/], ['1234567', /at least 8/], ['é'.repeat(600), /too long/]]);
  it('compares the repeated password', () => {
    expect(v.confirmProblem('a', 'a')).toBeNull();
    expect(v.confirmProblem('', 'a')).toMatch(/again/);
    expect(v.confirmProblem('b', 'a')).toMatch(/don’t match/);
  });
  table(v.totpProblem, [['123456', null], ['123 456', null], ['', /Enter the code/], ['12345', /6 digits/], ['12345a', /6 digits/]]);
  table(v.recoveryCodeProblem, [['abcd-efgh-2345-67ab', null], ['', /recovery code/], ['short', /doesn’t look/], ['abcd-efgh-0189-67ab', /doesn’t look/]]);
  table(v.totpOrRecoveryProblem, [['123456', null], ['abcd-efgh-2345-67ab', null], ['', /Enter a code/], ['1234', /6 digits/]]);
});

describe('traffic values', () => {
  table(v.addressProblem, [['203.0.113.7', null], ['2001:db8::/32', null], ['', /Enter an address/], ['203.0.113', /IPv4 or IPv6/], ['203.0.113.999', /IPv4 or IPv6/]]);
  table(v.singleAddressProblem, [['203.0.113.7', null], ['203.0.113.0/24', /one IPv4/], ['host', /one IPv4/]]);
  table(v.statusCodeProblem, [['404', null], ['', /Enter a status code/], ['600', /100 to 599/], ['4xx', /100 to 599/]]);
  table(v.statusOrClassProblem, [['404', null], ['5XX', null], ['6xx', /class/], ['4x', /class/]]);
  table(v.headerNameProblem, [['X-Custom-IP', null], ['', /header name/], ['X Custom', /letters/], ['X-Custom:', /letters/], ['a'.repeat(257), /256/]]);
  table(v.pathProblem, [['/health', null], ['', /Enter a path/], ['health', /starts with/], ['/a b', /spaces/], [`/${'a'.repeat(2050)}`, /2,048/]]);
  table(v.traefikNameProblem, [['web@docker', null], ['', /service name/], ['web docker', /no spaces/], ['a'.repeat(257), /256/]]);
  table(v.hostProblem, [
    ['app.example.com', null],
    ['app.example.com:8443', null],
    ['[2001:db8::1]:443', null],
    ['https://app.example.com', /host only/],
    ['app.example.com/x', /host only/],
    ['app example', /host name/],
    ['-app', /host name/],
    ['a'.repeat(254), /253/],
  ]);
  table(v.methodProblem, [['get', null], ['PATCH', null], ['FETCH', /HTTP method/]]);
});

describe('rangeProblems', () => {
  const now = new Date('2026-01-10T12:00').getTime();
  it.each([
    ['2026-01-01T00:00', '2026-01-02T00:00', null, null],
    ['', '', 'Enter a start.', 'Enter an end.'],
    ['2026-01-02T00:00', '2026-01-02T00:00', null, 'The end must be after the start.'],
    ['2026-02-01T00:00', '2026-02-02T00:00', 'The start is in the future.', null],
    ['2024-01-01T00:00', '2026-01-02T00:00', null, 'A range can be at most 400 days.'],
    ['x', 'y', 'Enter a full date and time.', 'Enter a full date and time.'],
  ])('%s to %s', (from, to, start, end) => {
    expect(v.rangeProblems(from, to, { now, required: true, maxDays: 400 })).toEqual({ from: start, to: end });
  });
  it('leaves an open end alone when neither is needed', () => {
    expect(v.rangeProblems('', '', { now })).toEqual({ from: null, to: null });
    expect(v.rangeProblems('2026-01-01T00:00', '', { now })).toEqual({ from: null, to: null });
  });
});
