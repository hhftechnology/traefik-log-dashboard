// The destination form: secrets write-only ("Unchanged", never shown), the
// server's test result for saved and unsaved settings, server refusals on
// the right field, 403, the keyboard path and both themes.
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { ApiError } from '@/api/client';
import { textContrast } from '@/test/contrast';
import { setTheme } from '@/test/theme';
import type { DeliveryTestResult, Destination, DestinationCreate, DestinationUpdate } from '@/utils/types/alerting';
import WebhookFormModal, { appriseUrlError, botTokenError, chatIdError, webhookUrlError } from './WebhookFormModal';

const T0 = '2026-01-02T03:04:05.678Z';

const stored: Destination = {
  id: 'dst_synthetic_1',
  name: 'Synthetic pager',
  type: 'webhook',
  enabled: true,
  target: 'https://pager.example.test/…/****',
  secretSet: true,
  chatId: null,
  createdAt: T0,
  updatedAt: T0,
};

const ok: DeliveryTestResult = { ok: true, statusCode: 204, durationMs: 42, error: null, message: null };

type Props = Parameters<typeof WebhookFormModal>[0];

async function open(props: Partial<Props> = {}) {
  const onSubmit = vi.fn<(body: DestinationCreate | DestinationUpdate) => Promise<void>>(async () => {});
  const onTest = vi.fn<(id: string) => Promise<DeliveryTestResult>>(async () => ok);
  const onTestDraft = vi.fn<(body: DestinationCreate) => Promise<DeliveryTestResult>>(async () => ok);
  const onOpenChange = vi.fn<(open: boolean) => void>();
  const screen = await render(
    <WebhookFormModal
      open
      destination={null}
      onSubmit={onSubmit}
      onTest={onTest}
      onTestDraft={onTestDraft}
      onOpenChange={onOpenChange}
      {...props}
    />,
  );
  return { screen, onSubmit, onTest, onTestDraft, onOpenChange };
}

describe('destination checks', () => {
  it('match the server’s', () => {
    expect(webhookUrlError('https://hooks.example.test/abc')).toBeNull();
    expect(webhookUrlError('http://hooks.example.test/abc')).toBe('The webhook URL must start with https://.');
    expect(webhookUrlError('https://user:pw@hooks.example.test')).toBe('The URL must not hold a user name or password.');
    expect(appriseUrlError('https://apprise.example.test/notify/alerts')).toBeNull();
    expect(appriseUrlError('https://apprise.example.test/base/notify/alerts/')).toBeNull();
    expect(appriseUrlError('https://apprise.example.test/notify')).toBe('The Apprise URL must end in /notify/<key>, with no query.');
    expect(appriseUrlError('https://apprise.example.test/notify/alerts?tag=x')).toBe('The Apprise URL must end in /notify/<key>, with no query.');
    expect(appriseUrlError('http://apprise.example.test/notify/alerts')).toBe('The Apprise URL must start with https://.');
    expect(appriseUrlError('')).toBe('Enter the Apprise URL.');
    expect(botTokenError('123456:ABCDEFGHIJKLMNOPQRSTUVWX')).toBeNull();
    expect(botTokenError('not-a-token')).toMatch(/BotFather/);
    expect(chatIdError('-1001234567890')).toBeNull();
    expect(chatIdError('@synthetic_alerts')).toBeNull();
    expect(chatIdError('a b')).toMatch(/number/);
  });
});

describe('WebhookFormModal', () => {
  it('adds a destination from the keyboard alone', async () => {
    const { screen, onSubmit, onOpenChange } = await open();
    await expect.element(screen.getByRole('dialog', { name: 'Add a destination' })).toBeVisible();
    await userEvent.click(screen.getByRole('textbox', { name: 'Name' }));
    await userEvent.keyboard('Synthetic chat room');
    await userEvent.fill(screen.getByLabelText('Webhook URL', { exact: true }), 'https://hooks.example.test/synthetic-path');
    await userEvent.keyboard('{Enter}');
    await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'Synthetic chat room',
      type: 'discord',
      enabled: true,
      webhookUrl: 'https://hooks.example.test/synthetic-path',
    });
    await vi.waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
  });

  it('starts an edit with the secret field empty and Unchanged, and leaves the secret alone', async () => {
    const { screen, onSubmit } = await open({ destination: stored });
    const field = screen.getByLabelText('Replace webhook URL');
    await expect.element(field).toHaveValue('');
    await expect.element(field).toHaveAttribute('placeholder', 'Unchanged');
    await expect.element(field).toHaveAttribute('type', 'password');
    await expect.element(screen.getByText(/A webhook URL is stored for https:\/\/pager\.example\.test/)).toBeVisible();
    await userEvent.fill(screen.getByRole('textbox', { name: 'Name' }), 'Synthetic renamed');
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await vi.waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit.mock.calls[0][0]).toEqual({ name: 'Synthetic renamed' });
  });

  it('asks for a Telegram bot token and chat ID', async () => {
    const { screen, onSubmit } = await open();
    await userEvent.fill(screen.getByRole('textbox', { name: 'Name' }), 'Synthetic bot');
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Type' }), 'telegram');
    await userEvent.click(screen.getByRole('button', { name: 'Add destination' }));
    await expect.element(screen.getByText('Enter the bot token.')).toBeVisible();
    await expect.element(screen.getByText('Enter the chat ID.')).toBeVisible();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('tests unsaved settings through the server and shows the result', async () => {
    const { screen, onTestDraft } = await open();
    await userEvent.fill(screen.getByRole('textbox', { name: 'Name' }), 'Synthetic chat room');
    await userEvent.fill(screen.getByLabelText('Webhook URL', { exact: true }), 'https://hooks.example.test/synthetic-path');
    await userEvent.click(screen.getByRole('button', { name: 'Send a test' }));
    await expect.element(screen.getByText('The destination accepted the test message.')).toBeVisible();
    await expect.element(screen.getByText('HTTP 204, 42 ms')).toBeVisible();
    expect(onTestDraft).toHaveBeenCalledOnce();
  });

  it('shows a failed test of the saved settings without any URL', async () => {
    const failed: DeliveryTestResult = {
      ok: false,
      statusCode: 404,
      durationMs: 15,
      error: null,
      message: 'The destination answered 404.',
    };
    const onTest = vi.fn<(id: string) => Promise<DeliveryTestResult>>(async () => failed);
    const { screen } = await open({ destination: stored, onTest });
    await userEvent.click(screen.getByRole('button', { name: 'Send a test' }));
    await expect.element(screen.getByText('The test message was not delivered.')).toBeVisible();
    await expect.element(screen.getByText('The destination answered 404. · HTTP 404, 15 ms')).toBeVisible();
    expect(onTest).toHaveBeenCalledWith('dst_synthetic_1');
  });

  it('puts a server refusal on the field it names', async () => {
    const refused = vi.fn(async () => {
      throw new ApiError(422, {
        error: 'validation_failed',
        message: 'The webhook URL’s host is a private or reserved address.',
        details: { field: 'webhookUrl' },
      });
    });
    const { screen } = await open({ onSubmit: refused });
    await userEvent.fill(screen.getByRole('textbox', { name: 'Name' }), 'Synthetic');
    await userEvent.fill(screen.getByLabelText('Webhook URL', { exact: true }), 'https://hooks.example.test/x');
    await userEvent.click(screen.getByRole('button', { name: 'Add destination' }));
    await expect.element(screen.getByText('The webhook URL’s host is a private or reserved address.')).toBeVisible();
  });

  it('says a 403 means no permission', async () => {
    const denied = vi.fn(async () => {
      throw new ApiError(403, { error: 'forbidden', message: 'You don’t have permission for this.' });
    });
    const { screen } = await open({ destination: stored, onSubmit: denied });
    await userEvent.fill(screen.getByRole('textbox', { name: 'Name' }), 'Synthetic renamed');
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
    await expect.element(screen.getByText(/don’t have permission to change notification destinations/)).toBeVisible();
  });

  it.each(['light', 'dark'] as const)('keeps the title readable in the %s theme', async (theme) => {
    setTheme(theme);
    const { screen } = await open({ destination: stored });
    const title = screen.getByRole('heading', { name: 'Edit “Synthetic pager”' });
    await expect.element(title).toBeVisible();
    expect(textContrast(title.element())).toBeGreaterThanOrEqual(4.5);
  });
});
