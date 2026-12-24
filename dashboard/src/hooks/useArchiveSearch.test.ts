// Archive search paging (T12.4's searchArchive): only set filters are sent,
// pages follow the server's token, a new search drops it, and a late answer
// to an older search never overwrites a newer one.
import { describe, expect, it } from 'vitest';
import { ApiError } from '@/api/client';
import { archiveQuery, createArchiveSearch, type ArchivePage } from './useArchiveSearch';

const record = (id: string) => ({
  id,
  time: '2026-01-02T03:04:05.678Z',
  clientIp: '203.0.113.0',
  method: 'GET',
  host: 'app.example.test',
  path: `/orders/${id}`,
  queryString: null,
  status: 502,
  durationMs: 125,
  sizeBytes: 5120,
  service: 'orders@docker',
  router: 'orders@docker',
  entryPoint: 'websecure',
});

const page = (ids: string[], nextCursor: string | null): ArchivePage => ({
  items: ids.map(record),
  nextCursor,
  range: { oldest: '2026-01-01T12:00:00.000Z', newest: '2026-01-02T03:10:00.000Z' },
  status: 'recording',
});

function fakeRequest(answers: Record<string, ArchivePage | ApiError | Promise<ArchivePage>>) {
  const paths: string[] = [];
  const request = (async (_method: string, path: string) => {
    paths.push(path);
    const query = path.split('?')[1];
    const answer = answers[query];
    if (answer === undefined) throw new Error(`no answer for ${query}`);
    if (answer instanceof ApiError) throw answer;
    return answer;
  }) as unknown as Parameters<typeof createArchiveSearch>[1];
  return { request, paths };
}

describe('archiveQuery', () => {
  it('sends only the filters that are set, with the page size and token', () => {
    expect(archiveQuery({ status: '5xx', host: ' ', pathPrefix: '/orders' }, null)).toBe('status=5xx&pathPrefix=%2Forders&limit=100');
    expect(archiveQuery({}, 'tok_2', 50)).toBe('limit=50&cursor=tok_2');
  });
});

describe('createArchiveSearch', () => {
  it('loads the first page, then the next one with the server’s token', async () => {
    const { request, paths } = fakeRequest({
      'status=5xx&limit=100': page(['1', '2'], 'tok_2'),
      'status=5xx&limit=100&cursor=tok_2': page(['3'], null),
    });
    const search = createArchiveSearch('agt_01', request);
    await search.search({ status: '5xx' });
    expect(search.getState()).toMatchObject({ phase: 'ready', nextCursor: 'tok_2', status: 'recording' });
    await search.more();
    expect(search.getState().items.map((r) => r.id)).toEqual(['1', '2', '3']);
    expect(search.getState().nextCursor).toBeNull();
    await search.more();
    expect(paths).toEqual(['/agents/agt_01/archive/records?status=5xx&limit=100', '/agents/agt_01/archive/records?status=5xx&limit=100&cursor=tok_2']);
  });

  it('a new search starts again without the old token', async () => {
    const { request, paths } = fakeRequest({
      'status=5xx&limit=100': page(['1'], 'tok_2'),
      'method=POST&limit=100': page(['9'], null),
    });
    const search = createArchiveSearch('agt_01', request);
    await search.search({ status: '5xx' });
    await search.search({ method: 'POST' });
    expect(search.getState().items.map((r) => r.id)).toEqual(['9']);
    expect(paths.at(-1)).toBe('/agents/agt_01/archive/records?method=POST&limit=100');
  });

  it('ignores a late answer to an older search', async () => {
    let finishOld: (value: ArchivePage) => void = () => undefined;
    const old = new Promise<ArchivePage>((resolve) => {
      finishOld = resolve;
    });
    const { request } = fakeRequest({ 'status=5xx&limit=100': old, 'status=4xx&limit=100': page(['new'], null) });
    const search = createArchiveSearch('agt_01', request);
    const first = search.search({ status: '5xx' });
    await search.search({ status: '4xx' });
    finishOld(page(['old'], null));
    await first;
    expect(search.getState().items.map((r) => r.id)).toEqual(['new']);
  });

  it('keeps the error of a refused search', async () => {
    const denied = new ApiError(403, { error: 'forbidden', message: 'Not allowed.', requestId: 'r1' });
    const { request } = fakeRequest({ 'limit=100': denied });
    const search = createArchiveSearch('agt_01', request);
    await search.search({});
    expect(search.getState()).toMatchObject({ phase: 'error', error: { status: 403 } });
  });
});
