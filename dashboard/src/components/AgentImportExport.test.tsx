// Import and export: the export file has no token, an import shows its
// conflicts and changes nothing until confirmed, each conflict has its own
// choice, and bad files, refusals and the read-only and denied states read
// clearly in both themes.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { Agent, ApiAgentImportResult } from '@/utils/types/agent';
import AgentImportExport, { type AgentImportExportProps } from './AgentImportExport';

const T0 = '2026-01-02T03:04:05.678Z';

const registered: Agent[] = [
  { id: 'agent-001', name: 'synthetic-registered', url: 'http://a.example.test:5000', source: 'user', number: 1, location: 'on-site' },
  { id: 'agent-env-1', name: 'synthetic-env', url: 'http://env.example.test:5000', source: 'env', number: 2, location: 'on-site' },
];

const file = new File(
  [
    JSON.stringify({
      format: 'v4',
      exportedAt: T0,
      agents: [
        { name: 'synthetic-new', url: 'http://new.example.test:5000', enabled: true, description: null },
        { name: 'synthetic-same-url', url: 'http://a.example.test:5000', enabled: true, description: null },
        { name: 'synthetic-env-url', url: 'http://env.example.test:5000', enabled: true, description: null },
      ],
    }),
  ],
  'agents.json',
  { type: 'application/json' },
);

const dryRun: ApiAgentImportResult = {
  created: 1,
  dryRun: true,
  skipped: [
    { index: 1, error: 'agent_url_exists', message: 'A registered agent has this URL.', agentId: 'agent-001' },
    { index: 2, error: 'agent_url_exists', message: 'A registered agent has this URL.', agentId: 'agent-env-1' },
  ],
};

function props(over: Partial<AgentImportExportProps> = {}): AgentImportExportProps {
  return {
    agents: registered,
    state: 'ready',
    canWrite: true,
    envOnly: false,
    onExport: vi.fn(async () => ({
      format: 'v4' as const,
      exportedAt: T0,
      agents: [{ name: 'synthetic-registered', url: 'http://a.example.test:5000', enabled: true, description: null }],
    })),
    onPreview: vi.fn(async () => dryRun),
    onApply: vi.fn(async () => ({ created: 1, updated: 1, skipped: [] })),
    ...over,
  };
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe('AgentImportExport', () => {
  it('downloads the export as a file without tokens', async () => {
    const blobs: Blob[] = [];
    vi.spyOn(URL, 'createObjectURL').mockImplementation((blob) => {
      blobs.push(blob as Blob);
      return 'blob:synthetic';
    });
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    const screen = await render(<AgentImportExport {...props()} />);
    await userEvent.click(screen.getByRole('button', { name: 'Export agents' }));
    await vi.waitFor(() => expect(blobs).toHaveLength(1));
    const text = await blobs[0].text();
    expect(JSON.parse(text).agents[0].name).toBe('synthetic-registered');
    expect(text).not.toContain('token');
  });

  it('previews conflicts, changes nothing until confirmed, and sends each choice', async () => {
    const onPreview = vi.fn(async () => dryRun);
    const onApply = vi.fn(async () => ({ created: 1, updated: 1, skipped: [] }));
    const screen = await render(<AgentImportExport {...props({ onPreview, onApply })} />);
    await userEvent.upload(screen.getByLabelText('Choose a file to import'), file);

    const preview = screen.getByRole('region', { name: 'Import preview' });
    await expect.element(preview.getByText('1 agent would be added.', { exact: false })).toBeVisible();
    await expect.element(preview.getByText('synthetic-same-url')).toBeVisible();
    await expect.element(preview.getByText(/managed by environment and can’t be replaced/)).toBeVisible();
    expect(onPreview).toHaveBeenCalledOnce();
    expect(onApply).not.toHaveBeenCalled();

    await userEvent.click(preview.getByRole('checkbox', { name: 'Replace “synthetic-registered” with this entry' }));
    await userEvent.click(preview.getByRole('button', { name: 'Import and replace 1 agent' }));
    expect(onApply).toHaveBeenCalledWith({
      format: 'v4',
      onConflict: 'replace',
      agents: [
        { name: 'synthetic-new', url: 'http://new.example.test:5000', enabled: true, description: null },
        { name: 'synthetic-same-url', url: 'http://a.example.test:5000', enabled: true, description: null },
      ],
    });
    await expect.element(screen.getByText(/Import finished: 1 agent added, 1 replaced/)).toBeVisible();
  });

  it('drops the preview on cancel without importing', async () => {
    const onApply = vi.fn();
    const screen = await render(<AgentImportExport {...props({ onApply })} />);
    await userEvent.upload(screen.getByLabelText('Choose a file to import'), file);
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await expect.element(screen.getByRole('region', { name: 'Import preview' })).not.toBeInTheDocument();
    expect(onApply).not.toHaveBeenCalled();
  });

  it('says what is wrong with a file it can’t read', async () => {
    const screen = await render(<AgentImportExport {...props()} />);
    await userEvent.upload(screen.getByLabelText('Choose a file to import'), new File(['not json'], 'bad.json', { type: 'application/json' }));
    await expect.element(screen.getByText('Couldn’t read the file')).toBeVisible();
    await expect.element(screen.getByText('The file is not valid JSON.')).toBeVisible();
  });

  it('shows a refused export', async () => {
    const onExport = vi.fn(async () => {
      throw new ApiError(403, { error: 'forbidden', message: 'You don’t have permission for this.' });
    });
    const screen = await render(<AgentImportExport {...props({ onExport })} />);
    await userEvent.click(screen.getByRole('button', { name: 'Export agents' }));
    await expect.element(screen.getByText('Couldn’t export the agents')).toBeVisible();
  });

  it('shows read-only, env-only and denied states', async () => {
    const readOnly = await render(<AgentImportExport {...props({ canWrite: false })} />);
    await expect.element(readOnly.getByText('Only users who can change agents can import or export them.')).toBeVisible();
    await readOnly.unmount();

    const envOnly = await render(<AgentImportExport {...props({ envOnly: true })} />);
    await expect.element(envOnly.getByText('Agents are managed by environment variables, so import is off.')).toBeVisible();
    await envOnly.unmount();

    const denied = await render(<AgentImportExport {...props({ state: 'denied' })} />);
    await expect.element(denied.getByText('You don’t have permission to see agents.')).toBeVisible();
  });

  it('reaches the export button from the keyboard', async () => {
    const onExport = vi.fn(async () => {
      throw new ApiError(500, { error: 'internal', message: 'x' });
    });
    const screen = await render(<AgentImportExport {...props({ onExport })} />);
    (screen.getByRole('button', { name: 'Export agents' }).element() as HTMLElement).focus();
    await userEvent.keyboard('{Enter}');
    expect(onExport).toHaveBeenCalledOnce();
  });

  it.each(['light', 'dark'] as const)('keeps headings readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(
      <div className="bg-surface-background-primary">
        <AgentImportExport {...props()} />
      </div>,
    );
    expect(textContrast(screen.getByRole('heading', { name: 'Export' }).element())).toBeGreaterThanOrEqual(4.5);
  });
});
