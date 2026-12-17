// Checks the generated API types (schema.d.ts, made from api/openapi.yaml by
// openapi-typescript) against the shared fixtures in api/fixtures, the same
// files the Go server bindings are tested with.
//
// The runtime checks read the generated file: every fixture's operation and
// status must be in it. The typed checks below are compile-time assertions,
// enforced by `pnpm run type-check`: a value the server does not know stays
// `null` in the type, never optional and never coerced to 0.
import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, expectTypeOf, it } from 'vitest';
import type { components, operations } from './schema';

const here = dirname(fileURLToPath(import.meta.url));
const fixturesDir = join(here, '..', '..', '..', 'api', 'fixtures');
const schemaFile = join(here, 'schema.d.ts');

interface Fixture {
  response: { status: number; body?: unknown };
}

type Schemas = components['schemas'];

// The JSON body of one answer of one operation.
type Body<Op extends keyof operations, Status extends keyof operations[Op]['responses']> =
  operations[Op]['responses'][Status] extends { content: { 'application/json': infer B } } ? B : never;

function readFixture(name: string): Fixture {
  return JSON.parse(readFileSync(join(fixturesDir, `${name}.json`), 'utf8')) as Fixture;
}

// Reads a fixture answer as the generated type of its operation and status.
function body<Op extends keyof operations, Status extends keyof operations[Op]['responses']>(
  operation: Op,
  status: Status,
  fixtureCase: string,
): Body<Op, Status> {
  const fixture = readFixture(`${operation}/${fixtureCase}`);
  expect(fixture.response.status).toBe(status);
  // A JSON round trip, as a client receives it.
  return JSON.parse(JSON.stringify(fixture.response.body)) as Body<Op, Status>;
}

// The operations and their answer statuses, read from the generated file.
function generatedOperations(): Map<string, Set<number>> {
  const text = readFileSync(schemaFile, 'utf8');
  const start = text.indexOf('export interface operations {');
  expect(start, 'schema.d.ts has no operations interface').toBeGreaterThanOrEqual(0);
  const ops = new Map<string, Set<number>>();
  let current: Set<number> | undefined;
  for (const line of text.slice(start).split('\n').slice(1)) {
    if (line === '}') break;
    const op = line.match(/^ {4}([A-Za-z0-9]+): \{$/);
    if (op) {
      current = new Set();
      ops.set(op[1], current);
      continue;
    }
    const status = line.match(/^ {12}(\d{3}): /);
    if (status && current) current.add(Number(status[1]));
  }
  return ops;
}

describe('generated types cover the fixtures', () => {
  const ops = generatedOperations();
  const dirs = readdirSync(fixturesDir, { withFileTypes: true })
    .filter((d) => d.isDirectory() && d.name !== 'stream')
    .map((d) => d.name)
    .sort();

  it('finds the fixtures and the operations', () => {
    expect(dirs.length).toBeGreaterThan(0);
    expect(ops.size).toBeGreaterThan(0);
  });

  for (const dir of dirs) {
    for (const file of readdirSync(join(fixturesDir, dir)).filter((f) => f.endsWith('.json')).sort()) {
      const name = `${dir}/${file.replace(/\.json$/, '')}`;
      it(`${name}: its operation and status are generated, and JSON keeps null and 0`, () => {
        const fixture = readFixture(name);
        expect(ops.has(dir), `no generated operation ${dir}`).toBe(true);
        expect([...(ops.get(dir) ?? [])]).toContain(fixture.response.status);
        if (fixture.response.body !== undefined) {
          expect(JSON.parse(JSON.stringify(fixture.response.body))).toStrictEqual(fixture.response.body);
        }
      });
    }
  }
});

describe('missing versus zero, through the generated types', () => {
  it('agent: description and lastCheckedAt are null when unknown', () => {
    const agent = body('getAgent', 200, 'missing-values');
    expectTypeOf(agent).toEqualTypeOf<Schemas['Agent']>();
    expectTypeOf(agent.description).toEqualTypeOf<string | null>();
    expectTypeOf(agent.lastCheckedAt).toEqualTypeOf<string | null>();
    expect(agent.description).toBeNull();
    expect(agent.lastCheckedAt).toBeNull();
  });

  it('agent health: latencyMs is null when unknown and 0 when measured as zero', () => {
    const unknown = body('getAgentHealth', 200, 'missing-values');
    expectTypeOf(unknown.latencyMs).toEqualTypeOf<number | null>();
    expectTypeOf(unknown.checkedAt).toEqualTypeOf<string | null>();
    expect(unknown.latencyMs).toBeNull();
    expect(unknown.checkedAt).toBeNull();

    const zero: Schemas['AgentHealth'] = JSON.parse(
      JSON.stringify({ ...unknown, status: 'online', latencyMs: 0 }),
    ) as Schemas['AgentHealth'];
    expect(zero.latencyMs).toBe(0);
    expect(zero.latencyMs).not.toBeNull();
  });

  it('agent list: a record with unknown values and no next page', () => {
    const page = body('listAgents', 200, 'missing-values');
    expectTypeOf(page.nextCursor).toEqualTypeOf<string | null>();
    expect(page.nextCursor).toBeNull();
    expect(page.items[0]?.lastCheckedAt).toBeNull();
  });

  it('overview: unknown totals and latencies are null', () => {
    const overview = body('getOverview', 200, 'missing-values');
    expectTypeOf(overview.requests.total).toEqualTypeOf<number | null>();
    expectTypeOf(overview.latency.p95Ms).toEqualTypeOf<number | null>();
    expect(overview.requests.total).toBeNull();
    expect(overview.latency.p95Ms).toBeNull();
  });

  it('access record: fields the log line lacks are null', () => {
    const record = body('getAccessLog', 200, 'missing-values');
    expectTypeOf(record.status).toEqualTypeOf<number | null>();
    expectTypeOf(record.durationMs).toEqualTypeOf<number | null>();
    expect(record.status).toBeNull();
    expect(record.durationMs).toBeNull();
    expect(record.sizeBytes).toBeNull();
  });

  it('traffic metrics: an interval without data is null, not 0', () => {
    const traffic = body('getTrafficMetrics', 200, 'missing-values');
    expectTypeOf(traffic.totals.requests).toEqualTypeOf<number | null>();
    expect(traffic.totals.requests).toBeNull();
    expect(traffic.series[0]?.requests).toBeNull();
  });

  it('versions: an agent that cannot be reached has a null version', () => {
    const versions = body('getVersions', 200, 'missing-values');
    expectTypeOf(versions.dashboard.commit).toEqualTypeOf<string | null>();
    expect(versions.dashboard.commit).toBeNull();
    expect(versions.agents[0]?.version).toBeNull();
  });

  it('errors share one shape with a stable code', () => {
    const error = body('getAgent', 401, 'unauthorized');
    expectTypeOf(error).toEqualTypeOf<Schemas['Error']>();
    expect(error.error).toBe('unauthorized');
    expect(typeof error.requestId).toBe('string');
  });
});
