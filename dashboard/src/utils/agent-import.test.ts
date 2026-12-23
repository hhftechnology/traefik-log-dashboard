// Import files: both formats are read, unknown fields are dropped, conflicts
// become one choice each, and the request carries only what the user chose.
import { describe, expect, it } from 'vitest';
import { buildImportRequest, buildPreview, exportFileName, ImportFileError, parseImportFile } from './agent-import';
import type { Agent } from './types/agent';

const registered: Agent[] = [
  { id: 'agent-001', name: 'synthetic-registered', url: 'http://a.example.test:5000', source: 'user', number: 1, location: 'on-site' },
  { id: 'agent-env-1', name: 'synthetic-env', url: 'http://env.example.test:5000', source: 'env', number: 2, location: 'on-site' },
];

const v4File = JSON.stringify({
  format: 'v4',
  exportedAt: '2026-01-02T03:04:05.678Z',
  agents: [
    { name: 'synthetic-new', url: 'http://new.example.test:5000', enabled: true, description: null },
    { name: 'synthetic-same-url', url: 'http://a.example.test:5000', enabled: false, description: 'x' },
    { name: 'synthetic-env-url', url: 'http://env.example.test:5000', enabled: true, description: null },
    { name: 'synthetic-bad', url: 'ftp://bad.example.test', enabled: true, description: null },
  ],
});

describe('parseImportFile', () => {
  it('reads a v4 export', () => {
    const parsed = parseImportFile(v4File);
    expect(parsed.format).toBe('v4');
    expect(parsed.agents).toHaveLength(4);
    expect(parsed.agents[1]).toEqual({ name: 'synthetic-same-url', url: 'http://a.example.test:5000', enabled: false, description: 'x' });
  });

  it('reads the v3 browser list and drops fields the server refuses', () => {
    const parsed = parseImportFile(
      JSON.stringify({
        version: '1.0',
        agents: [{ id: 'agent-001', name: 'v3', url: 'http://v3.example.test:5000', token: 'synthetic-agent-token', location: 'on-site', number: 1, tags: ['x'] }],
      }),
    );
    expect(parsed.format).toBe('v3-browser');
    expect(parsed.agents[0]).toEqual({
      name: 'v3',
      url: 'http://v3.example.test:5000',
      enabled: true,
      description: null,
      token: 'synthetic-agent-token',
    });
  });

  it('refuses files that are not agent lists', () => {
    expect(() => parseImportFile('not json')).toThrow(ImportFileError);
    expect(() => parseImportFile('{"agents": []}')).toThrow('The file lists no agents.');
    expect(() => parseImportFile('{"other": 1}')).toThrow(ImportFileError);
    expect(() => parseImportFile('[{"name": "x"}]')).toThrow('Entry 1 needs a name and a URL.');
  });
});

describe('preview and request', () => {
  const parsed = parseImportFile(v4File);
  const preview = buildPreview(
    parsed,
    {
      created: 1,
      dryRun: true,
      skipped: [
        { index: 1, error: 'agent_url_exists', message: 'A registered agent has this URL.', agentId: 'agent-001' },
        { index: 2, error: 'agent_url_exists', message: 'A registered agent has this URL.', agentId: 'agent-env-1' },
        { index: 3, error: 'validation_failed', message: 'url must be http or https.' },
      ],
    },
    registered,
  );

  it('lists each conflict, marks environment agents as never replaced, and keeps refusals apart', () => {
    expect(preview.newCount).toBe(1);
    expect(preview.conflicts.map((c) => [c.name, c.existingName, c.replaceable, c.envManaged])).toEqual([
      ['synthetic-same-url', 'synthetic-registered', true, false],
      ['synthetic-env-url', 'synthetic-env', false, true],
    ]);
    expect(preview.problems).toEqual([{ index: 3, name: 'synthetic-bad', message: 'url must be http or https.' }]);
  });

  it('skips every conflict unless the user picks replace', () => {
    const request = buildImportRequest(preview, {});
    expect(request.onConflict).toBe('skip');
    expect(request.agents.map((a) => a.name)).toEqual(['synthetic-new']);
  });

  it('asks for replace only with the conflicts the user chose, never an environment agent', () => {
    const request = buildImportRequest(preview, { 1: 'replace', 2: 'replace' });
    expect(request.onConflict).toBe('replace');
    expect(request.agents.map((a) => a.name)).toEqual(['synthetic-new', 'synthetic-same-url']);
  });

  it('names the export file by day', () => {
    expect(exportFileName('2026-01-02T03:04:05.678Z')).toBe('tld-agents-2026-01-02.json');
  });
});
