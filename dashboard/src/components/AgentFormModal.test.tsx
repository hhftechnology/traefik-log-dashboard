// The agent form: URL checks, a write-only token, server refusals shown on
// the right field, the connection test, the keyboard path and both themes.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import type { AgentFormValues } from '@/utils/stores/agent-store';
import type { Agent } from '@/utils/types/agent';
import AgentFormModal from './AgentFormModal';

const stored: Agent = {
  id: 'agent-001',
  name: 'synthetic-edge',
  url: 'http://traefik-agent:5000',
  source: 'user',
  enabled: true,
  tokenSet: true,
  health: 'online',
  lastCheckedAt: null,
  number: 1,
  location: 'on-site',
};

type Props = Parameters<typeof AgentFormModal>[0];

async function open(props: Partial<Props> = {}) {
  const onSubmit = vi.fn<(values: AgentFormValues) => Promise<void>>(async () => {});
  const onOpenChange = vi.fn<(open: boolean) => void>();
  const screen = await render(
    <AgentFormModal open agent={null} onSubmit={props.onSubmit ?? onSubmit} onOpenChange={onOpenChange} {...props} />,
  );
  return { screen, onSubmit, onOpenChange };
}

describe('AgentFormModal', () => {
  it('adds an agent with its token, from the keyboard alone', async () => {
    const { screen, onSubmit, onOpenChange } = await open();
    await expect.element(screen.getByRole('dialog', { name: 'Add an agent' })).toBeVisible();

    await userEvent.click(screen.getByRole('textbox', { name: 'Name' }));
    await userEvent.keyboard('synthetic-new');
    await userEvent.tab();
    await userEvent.keyboard('http://agent-02.example.test:5000');
    await userEvent.fill(screen.getByLabelText('Token'), 'synthetic-agent-token');
    await userEvent.keyboard('{Enter}');

    await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'synthetic-new',
      url: 'http://agent-02.example.test:5000',
      description: '',
      enabled: true,
      token: 'synthetic-agent-token',
    });
    await vi.waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
  });

  it('shows what to fix and sends nothing when the URL is wrong', async () => {
    const { screen, onSubmit } = await open();
    await userEvent.fill(screen.getByRole('textbox', { name: 'Name' }), 'synthetic');
    await userEvent.fill(screen.getByRole('textbox', { name: 'Agent URL' }), 'ftp://agent.example.test');
    await userEvent.click(screen.getByRole('button', { name: 'Add agent' }));
    await expect.element(screen.getByText('The URL must start with http:// or https://.')).toBeVisible();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('says what is wrong once a field is left, and follows the typing after that', async () => {
    const { screen, onSubmit } = await open();
    const url = screen.getByRole('textbox', { name: 'Agent URL' });
    await userEvent.fill(url, 'traefik-agent');
    await expect.element(screen.getByText(/Enter a full URL/)).not.toBeInTheDocument();
    await userEvent.tab();
    await expect.element(screen.getByText(/Enter a full URL/)).toBeVisible();
    await expect.element(url).toHaveAttribute('aria-invalid', 'true');
    await userEvent.fill(url, 'http://traefik-agent:5000');
    await expect.element(screen.getByText(/Enter a full URL/)).not.toBeInTheDocument();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('takes the person to the first field that needs fixing', async () => {
    const { screen, onSubmit } = await open();
    await userEvent.click(screen.getByRole('button', { name: 'Add agent' }));
    await expect.element(screen.getByText('Enter a name.')).toBeVisible();
    await expect.element(screen.getByText('Enter the agent URL.')).toBeVisible();
    await expect.element(screen.getByRole('textbox', { name: 'Name' })).toHaveFocus();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('refuses a token with a space in it, and an empty replacement', async () => {
    const { screen, onSubmit } = await open({ agent: stored });
    await userEvent.click(screen.getByRole('button', { name: 'Replace token' }));
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await expect.element(screen.getByText('Enter the new token.')).toBeVisible();
    await userEvent.fill(screen.getByLabelText('New token'), 'synthetic token');
    await expect.element(screen.getByText(/A token has no spaces/)).toBeVisible();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('never shows a stored token and keeps it unless replaced', async () => {
    const { screen, onSubmit } = await open({ agent: stored });
    await expect.element(screen.getByText('A token is stored. It is never shown here.')).toBeVisible();
    expect(document.querySelector('input[name="agentToken"]')).toBeNull();

    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit.mock.calls[0][0]).not.toHaveProperty('token');
  });

  it('replaces the token through a password field', async () => {
    const { screen, onSubmit } = await open({ agent: stored });
    await userEvent.click(screen.getByRole('button', { name: 'Replace token' }));
    const input = screen.getByLabelText('New token');
    await expect.element(input).toHaveAttribute('type', 'password');
    await expect.element(input).toHaveValue('');
    await userEvent.fill(input, 'synthetic-replacement');
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ token: 'synthetic-replacement' });
  });

  it('removes the token on request', async () => {
    const { screen, onSubmit } = await open({ agent: stored });
    await userEvent.click(screen.getByRole('button', { name: 'Remove token' }));
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ token: null });
  });

  it('puts a URL conflict on the URL field', async () => {
    const conflict = vi.fn(async () => {
      throw new ApiError(409, { error: 'agent_url_exists', message: 'A registered agent has this URL.' });
    });
    const { screen } = await open({ agent: stored, onSubmit: conflict });
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await expect.element(screen.getByText('Another agent already has this URL.')).toBeVisible();
  });

  it('shows a refusal it can’t place on a field at the top of the form', async () => {
    const denied = vi.fn(async () => {
      throw new ApiError(403, { error: 'forbidden', message: 'You don’t have permission for this.' });
    });
    const { screen } = await open({ agent: stored, onSubmit: denied });
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await expect.element(screen.getByText('You don’t have permission for this.')).toBeVisible();
  });

  it('shows Saving while the server answers', async () => {
    let finish: () => void = () => {};
    const slow = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)));
    const { screen } = await open({ agent: stored, onSubmit: slow });
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await expect.element(screen.getByRole('button', { name: 'Saving…' })).toBeDisabled();
    finish();
  });

  it('tests the saved connection and names an unresolved host, issue 230', async () => {
    const onTestConnection = vi.fn(async () => ({
      agentId: 'agent-001',
      status: 'offline' as const,
      checkedAt: '2026-01-02T03:04:05.678Z',
      latencyMs: null,
      version: null,
      error: 'agent_unresolvable' as const,
      message: 'the agent host does not resolve',
    }));
    const { screen } = await open({ agent: stored, onTestConnection });
    await userEvent.click(screen.getByRole('button', { name: 'Test connection' }));
    await expect.element(screen.getByText('Unresolved host')).toBeVisible();
    await expect.element(screen.getByText(/The host “traefik-agent” does not resolve/)).toBeVisible();
    expect(onTestConnection).toHaveBeenCalledWith('agent-001');
  });

  it.each(['light', 'dark'] as const)('keeps the title readable in the %s theme', async (theme) => {
    setTheme(theme);
    const { screen } = await open({ agent: stored });
    const title = screen.getByRole('heading', { name: 'Edit “synthetic-edge”' });
    await expect.element(title).toBeVisible();
    expect(textContrast(title.element())).toBeGreaterThanOrEqual(4.5);
  });
});
