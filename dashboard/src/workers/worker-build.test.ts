// @vitest-environment node
//
// Builds the worker URL module with the project's own Vite config, as a
// production build, and checks that the module worker is emitted as its own
// asset and that its URL carries the base path.
import path from 'node:path';
import { describe, expect, it } from 'vitest';

type OutputItem = { type: 'chunk' | 'asset'; fileName: string; code?: string };

const dashboardRoot = path.resolve(__dirname, '../..');

async function buildWorkerUrl(base: string): Promise<OutputItem[]> {
  // Imported here so the test loads the dashboard's own Vite, not the one
  // that runs the tests.
  const { build } = await import('vite');
  const result = await build({
    configFile: path.join(dashboardRoot, 'vite.config.ts'),
    root: dashboardRoot,
    base,
    mode: 'production',
    logLevel: 'silent',
    build: {
      write: false,
      emptyOutDir: false,
      rolldownOptions: {
        input: path.join(dashboardRoot, 'src/workers/worker-url.ts'),
        // Keep the entry's export, or the unused worker URL is dropped.
        preserveEntrySignatures: 'strict',
      },
    },
  });
  const outputs = Array.isArray(result) ? result : [result];
  return outputs.flatMap((o) => ('output' in o ? (o.output as OutputItem[]) : []));
}

describe('module worker build', () => {
  it.each(['/', '/tld/'])('emits the worker and its URL under base %s', async (base) => {
    const output = await buildWorkerUrl(base);
    const worker = output.find((item) => /noop\.worker-[\w-]+\.js$/.test(item.fileName));
    expect(worker, 'the worker is emitted as its own file').toBeDefined();

    const entry = output.find((item) => item.type === 'chunk' && item.fileName !== worker?.fileName);
    expect(entry?.code).toContain(`${base}${worker?.fileName}`);
  }, 60_000);

  // The default relative base (vite.config.ts) is what lets one build serve
  // any DASHBOARD_BASE_PATH: the worker URL must then resolve against the
  // module that loads it, not against the page.
  it('resolves the worker against its module under the default relative base', async () => {
    const output = await buildWorkerUrl('./');
    const worker = output.find((item) => /noop\.worker-[\w-]+\.js$/.test(item.fileName));
    expect(worker, 'the worker is emitted as its own file').toBeDefined();

    const entry = output.find((item) => item.type === 'chunk' && item.fileName !== worker?.fileName);
    expect(entry?.code).toContain(path.basename(worker!.fileName));
    expect(entry?.code).toContain('import.meta.url');
    expect(entry?.code).not.toMatch(/["'`]\/assets\//);
  }, 60_000);
});
