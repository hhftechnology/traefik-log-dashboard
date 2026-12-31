// Add or edit a notification destination: a generic webhook, Discord, Slack
// or Telegram. The server delivers every notification; this form only saves
// settings and asks the server to send a test.
//
// The webhook URL and the Telegram bot token are write-only. When editing,
// their field starts empty with "Unchanged" in it: leaving it empty keeps the
// stored value, typing replaces it. The stored value is never shown, and what
// was typed is cleared once it is sent.
import { useState, type FormEvent } from 'react';
import { KeyRound, Send } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Checkbox } from '@/yads/components/Checkbox';
import { Dialog } from '@/yads/components/Dialog';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { ApiError, errorText } from '@/api/client';
import { SelectField } from '@/components/alerts/SelectField';
import { DESTINATION_TYPE_LABELS } from '@/utils/alert-rules';
import type {
  DeliveryTestResult,
  Destination,
  DestinationCreate,
  DestinationType,
  DestinationUpdate,
} from '@/utils/types/alerting';

export interface WebhookFormModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The destination to edit; null adds one. */
  destination: Destination | null;
  onSubmit: (body: DestinationCreate | DestinationUpdate) => Promise<void>;
  /** Tests the saved destination (testNotificationDestination). */
  onTest: (id: string) => Promise<DeliveryTestResult>;
  /** Tests settings not saved yet (testNotificationDraft). */
  onTestDraft: (body: DestinationCreate) => Promise<DeliveryTestResult>;
}

/**
 * The types offered. The contract's enum also drives the server; a type the
 * server can't send yet is refused there with a message on the type field.
 */
export const DESTINATION_TYPES: readonly DestinationType[] = ['apprise', 'discord', 'slack', 'telegram', 'webhook'];

const TYPE_HELP: Record<DestinationType, string> = {
  apprise: 'The Apprise API URL for a saved configuration, ending in /notify/<key>. Apprise passes the alert on to its own services, such as ntfy.',
  discord: 'The webhook URL from the Discord channel’s Integrations settings.',
  slack: 'The incoming webhook URL from your Slack app.',
  telegram: 'The bot token from BotFather and the chat that receives the messages.',
  webhook: 'Any https endpoint. It receives a JSON body with title, message, timestamp and metadata.',
};

/** The Apprise API's endpoint for a saved configuration, behind any path prefix. */
const APPRISE_PATH = /^(\/[^?#]*)?\/notify\/[A-Za-z0-9_-]{1,128}\/?$/;

/** Why an Apprise API URL can't be saved, or null. Mirrors the server's checks. */
export function appriseUrlError(raw: string): string | null {
  const base = webhookUrlError(raw);
  if (base) return base.replace('webhook URL', 'Apprise URL');
  const url = new URL(raw.trim());
  if (url.search !== '' || url.hash !== '' || !APPRISE_PATH.test(url.pathname)) {
    return 'The Apprise URL must end in /notify/<key>, with no query.';
  }
  return null;
}

const BOT_TOKEN = /^[0-9]{1,20}:[A-Za-z0-9_-]{20,200}$/;
const CHAT_ID = /^(-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{3,62})$/;

/** Why a webhook URL can't be saved, or null. Mirrors the server's checks. */
export function webhookUrlError(raw: string): string | null {
  const value = raw.trim();
  if (value === '') return 'Enter the webhook URL.';
  if (value.length > 2048) return 'The URL is longer than 2,048 characters.';
  if (/\s/.test(value)) return 'The URL can’t contain spaces.';
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return 'Enter a full URL that starts with https://.';
  }
  if (url.protocol !== 'https:') return 'The webhook URL must start with https://.';
  if (!url.hostname) return 'The URL needs a host name.';
  if (url.username || url.password) return 'The URL must not hold a user name or password.';
  return null;
}

export function botTokenError(raw: string): string | null {
  const value = raw.trim();
  if (value === '') return 'Enter the bot token.';
  return BOT_TOKEN.test(value) ? null : 'The bot token must look like 123456:ABC-DEF…, as BotFather gives it.';
}

export function chatIdError(raw: string): string | null {
  const value = raw.trim();
  if (value === '') return 'Enter the chat ID.';
  return CHAT_ID.test(value) ? null : 'Use a number, such as -1001234567890, or a channel name such as @alerts.';
}

function testSummary(result: DeliveryTestResult): string {
  const parts: string[] = [];
  if (result.statusCode !== null) parts.push(`HTTP ${result.statusCode}`);
  if (result.durationMs !== null) parts.push(`${Math.round(result.durationMs)} ms`);
  return parts.join(', ');
}

export function TestResult({ result }: { result: DeliveryTestResult | 'failed' | null }) {
  return (
    <div role="status" aria-live="polite">
      {result === 'failed' && <Banner type="danger" title="The test could not be sent. Try again in a moment." />}
      {result && result !== 'failed' && result.ok && (
        <Banner type="success" title="The destination accepted the test message.">
          {testSummary(result) || null}
        </Banner>
      )}
      {result && result !== 'failed' && !result.ok && (
        <Banner type="danger" title="The test message was not delivered.">
          {[result.message, testSummary(result)].filter(Boolean).join(' · ') || 'The destination did not accept it.'}
        </Banner>
      )}
    </div>
  );
}

function DestinationForm({
  destination,
  onSubmit,
  onTest,
  onTestDraft,
  onDone,
}: Omit<WebhookFormModalProps, 'open' | 'onOpenChange'> & { onDone: () => void }) {
  const editing = destination !== null;
  const [name, setName] = useState(destination?.name ?? '');
  const [type, setType] = useState<DestinationType>(destination?.type ?? 'discord');
  const [enabled, setEnabled] = useState(destination?.enabled ?? true);
  const [secret, setSecret] = useState('');
  const [chatId, setChatId] = useState(destination?.chatId ?? '');
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [serverErrors, setServerErrors] = useState<Record<string, string>>({});
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<DeliveryTestResult | 'failed' | null>(null);

  const telegram = type === 'telegram';
  const apprise = type === 'apprise';
  const urlName = apprise ? 'Apprise URL' : 'Webhook URL';
  const secretField = telegram ? 'botToken' : 'webhookUrl';
  const stored = editing && destination.secretSet;
  const secretLabel = telegram
    ? stored
      ? 'Replace bot token'
      : 'Bot token'
    : stored
      ? `Replace ${apprise ? 'Apprise URL' : 'webhook URL'}`
      : urlName;

  const checks = (): Record<string, string> => {
    const out: Record<string, string> = {};
    const n = name.trim();
    if (n === '') out.name = 'Enter a name.';
    else if ([...n].length > 256) out.name = 'Use at most 256 characters.';
    if (secret.trim() !== '' || !stored) {
      const e = telegram ? botTokenError(secret) : apprise ? appriseUrlError(secret) : webhookUrlError(secret);
      if (e) out[secretField] = e;
    }
    if (telegram) {
      const e = chatIdError(chatId);
      if (e) out.chatId = e;
    }
    return out;
  };

  const localErrors = touched ? checks() : {};
  const errorFor = (field: string): string | undefined => localErrors[field] ?? serverErrors[field];

  const createBody = (): DestinationCreate => {
    const body: DestinationCreate = { name: name.trim(), type, enabled };
    if (telegram) {
      body.botToken = secret.trim();
      body.chatId = chatId.trim();
    } else {
      body.webhookUrl = secret.trim();
    }
    return body;
  };

  const updateBody = (): DestinationUpdate => {
    const body: DestinationUpdate = {};
    if (name.trim() !== destination?.name) body.name = name.trim();
    if (enabled !== destination?.enabled) body.enabled = enabled;
    if (secret.trim() !== '') {
      if (telegram) body.botToken = secret.trim();
      else body.webhookUrl = secret.trim();
    }
    if (telegram && chatId.trim() !== (destination?.chatId ?? '')) body.chatId = chatId.trim();
    return body;
  };

  const placeServerError = (error: unknown, fallback: string) => {
    if (error instanceof ApiError && error.field && ['name', 'type', 'webhookUrl', 'botToken', 'chatId'].includes(error.field)) {
      setServerErrors({ [error.field]: errorText(error) });
    } else if (error instanceof ApiError && error.status === 403) {
      setFormError('You don’t have permission to change notification destinations. Ask an administrator.');
    } else {
      setFormError(errorText(error, fallback));
    }
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setTouched(true);
    if (Object.keys(checks()).length > 0) return;
    const body = editing ? updateBody() : createBody();
    if (editing && Object.keys(body).length === 0) {
      onDone();
      return;
    }
    setBusy(true);
    setFormError(null);
    setServerErrors({});
    try {
      await onSubmit(body);
      setSecret('');
      onDone();
    } catch (error) {
      placeServerError(error, 'The destination could not be saved. Try again.');
    } finally {
      setBusy(false);
    }
  };

  const test = async () => {
    setTestResult(null);
    setServerErrors({});
    setFormError(null);
    if (!editing) {
      setTouched(true);
      if (Object.keys(checks()).length > 0) return;
    }
    setTesting(true);
    try {
      setTestResult(editing ? await onTest(destination.id) : await onTestDraft(createBody()));
    } catch (error) {
      if (error instanceof ApiError && (error.field || error.status === 403 || error.status === 429)) {
        placeServerError(error, 'The test could not be sent.');
      } else {
        setTestResult('failed');
      }
    } finally {
      setTesting(false);
    }
  };

  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={submit}
      noValidate
      aria-label={editing ? `Edit ${destination.name}` : 'Add a destination'}
    >
      {formError && <Banner type="danger" title={formError} />}
      <Field label="Name" error={errorFor('name')}>
        <Input
          name="destinationName"
          maxLength={256}
          value={name}
          invalid={Boolean(errorFor('name'))}
          onChange={(e) => setName(e.target.value)}
        />
      </Field>
      <SelectField
        label="Type"
        name="destinationType"
        value={type}
        disabled={editing}
        error={errorFor('type')}
        description={editing ? 'The type can’t be changed. Add a new destination for another type.' : TYPE_HELP[type]}
        options={DESTINATION_TYPES.map((t) => ({ value: t, label: t === 'webhook' ? 'Generic webhook' : DESTINATION_TYPE_LABELS[t] }))}
        onChange={(value) => {
          setType(value as DestinationType);
          setSecret('');
          setServerErrors({});
          setTestResult(null);
        }}
      />
      <Checkbox
        name="destinationEnabled"
        label="Enabled"
        description="Disabled destinations get no notifications, and their waiting deliveries are cancelled."
        checked={enabled}
        onCheckedChange={(checked: boolean) => setEnabled(checked)}
      />

      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 flex items-center gap-2 text-base font-semibold text-content-emphasized">
          <Icon icon={KeyRound} /> {telegram ? 'Bot token' : urlName}
        </legend>
        {editing && (
          <p className="text-sm text-content-subtle">
            {stored
              ? `A ${telegram ? 'bot token' : 'webhook URL'} is stored${destination.target ? ` for ${destination.target}` : ''}. It is never shown. Leave the field empty to keep it.`
              : `No ${telegram ? 'bot token' : 'webhook URL'} is stored.`}
          </p>
        )}
        <Field
          label={secretLabel}
          description={editing ? undefined : 'Stored encrypted on the server and never shown again.'}
          error={errorFor(secretField)}
        >
          <Input
            name={secretField}
            type="password"
            autoComplete="off"
            spellCheck={false}
            placeholder={stored ? 'Unchanged' : telegram ? '123456:ABC-DEF…' : 'https://…'}
            value={secret}
            invalid={Boolean(errorFor(secretField))}
            onChange={(e) => setSecret(e.target.value)}
          />
        </Field>
        {telegram && (
          <Field label="Chat ID" description="A number such as -1001234567890, or a channel name such as @alerts." error={errorFor('chatId')}>
            <Input
              name="chatId"
              spellCheck={false}
              maxLength={64}
              value={chatId}
              invalid={Boolean(errorFor('chatId'))}
              onChange={(e) => setChatId(e.target.value)}
            />
          </Field>
        )}
      </fieldset>

      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Button appearance="secondary" size="small" startIcon={Send} onClick={test} disabled={testing || busy}>
            {testing ? 'Sending…' : 'Send a test'}
          </Button>
          <span className="text-sm text-content-subtle">
            {editing
              ? 'The server sends a test message with the saved settings. Save changes first to test them.'
              : 'The server sends a test message with these settings, before you save.'}
          </span>
        </div>
        <TestResult result={testResult} />
      </div>

      <div className="flex justify-end gap-2">
        <Dialog.Close render={<Button appearance="secondary">Cancel</Button>} />
        <Button appearance="primary" type="submit" disabled={busy}>
          {busy ? 'Saving…' : editing ? 'Save changes' : 'Add destination'}
        </Button>
      </div>
    </form>
  );
}

export default function WebhookFormModal({ open, onOpenChange, destination, onSubmit, onTest, onTestDraft }: WebhookFormModalProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <Dialog.Popup width={560}>
        <Dialog.Title>{destination ? `Edit “${destination.name}”` : 'Add a destination'}</Dialog.Title>
        <Dialog.Body>
          {open && (
            <DestinationForm
              key={destination?.id ?? 'new'}
              destination={destination}
              onSubmit={onSubmit}
              onTest={onTest}
              onTestDraft={onTestDraft}
              onDone={() => onOpenChange(false)}
            />
          )}
        </Dialog.Body>
      </Dialog.Popup>
    </Dialog>
  );
}
