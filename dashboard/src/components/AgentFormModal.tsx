// Add or edit one agent: a YADS Dialog with Fields for the name, URL,
// description and enabled flag, and a write-only token. A stored token is
// never shown; the form can replace it or remove it, and leaves it alone
// otherwise. "Test connection" asks the server to check the saved agent now.
import { useState, type FormEvent } from 'react';
import { KeyRound, PlugZap } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Checkbox } from '@/yads/components/Checkbox';
import { Dialog } from '@/yads/components/Dialog';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { ApiError, errorText } from '@/api/client';
import { describeHealth } from '@/utils/agent-health';
import type { AgentFormValues } from '@/utils/stores/agent-store';
import type { Agent, ApiAgentHealth } from '@/utils/types/agent';

export interface AgentFormModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The agent to edit; null adds a new one. */
  agent: Agent | null;
  onSubmit: (values: AgentFormValues) => Promise<void>;
  /** Checks the saved agent now (checkAgentHealth). */
  onTestConnection?: (agentId: string) => Promise<ApiAgentHealth | null>;
}

type TokenMode = 'keep' | 'replace' | 'remove';

/** Why a URL can't be saved, or null. Plain http(s) with a host, no credentials. */
export function agentUrlError(raw: string): string | null {
  const value = raw.trim();
  if (value === '') return 'Enter the agent URL.';
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return 'Enter a full URL, such as http://traefik-agent:5000.';
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') return 'The URL must start with http:// or https://.';
  if (!url.hostname) return 'The URL needs a host name.';
  if (url.username || url.password) return 'Put the token in the token field, not in the URL.';
  if (url.hash) return 'Remove the # part from the URL.';
  return null;
}

function bannerType(tone: string): 'success' | 'warning' | 'danger' | 'info' {
  if (tone === 'success') return 'success';
  if (tone === 'warning') return 'warning';
  if (tone === 'danger') return 'danger';
  return 'info';
}

function AgentForm({
  agent,
  onSubmit,
  onTestConnection,
  onDone,
}: Omit<AgentFormModalProps, 'open' | 'onOpenChange'> & { onDone: () => void }) {
  const [name, setName] = useState(agent?.name ?? '');
  const [url, setUrl] = useState(agent?.url ?? '');
  const [description, setDescription] = useState(agent?.description ?? '');
  const [enabled, setEnabled] = useState(agent?.enabled ?? true);
  const [tokenMode, setTokenMode] = useState<TokenMode>(agent ? 'keep' : 'replace');
  const [token, setToken] = useState('');
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<ApiAgentHealth | 'failed' | null>(null);

  const nameError = (touched && name.trim() === '' ? 'Enter a name.' : null) ?? fieldErrors.name;
  const urlError = (touched ? agentUrlError(url) : null) ?? fieldErrors.url;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setTouched(true);
    if (name.trim() === '' || agentUrlError(url)) return;
    const values: AgentFormValues = {
      name: name.trim(),
      url: url.trim(),
      description: description.trim(),
      enabled,
    };
    if (tokenMode === 'replace' && token !== '') values.token = token;
    if (tokenMode === 'remove') values.token = null;
    setBusy(true);
    setFormError(null);
    setFieldErrors({});
    try {
      await onSubmit(values);
      setToken('');
      onDone();
    } catch (error) {
      if (error instanceof ApiError && error.code === 'agent_url_exists') {
        setFieldErrors({ url: 'Another agent already has this URL.' });
      } else if (error instanceof ApiError && error.field && ['name', 'url', 'description', 'token'].includes(error.field)) {
        setFieldErrors({ [error.field]: errorText(error) });
      } else {
        setFormError(errorText(error, 'The agent could not be saved. Try again.'));
      }
    } finally {
      setBusy(false);
    }
  };

  const test = async () => {
    if (!agent || !onTestConnection) return;
    setTesting(true);
    setTestResult(null);
    try {
      setTestResult((await onTestConnection(agent.id)) ?? 'failed');
    } catch {
      setTestResult('failed');
    } finally {
      setTesting(false);
    }
  };

  const testDescription =
    testResult && testResult !== 'failed' && agent ? describeHealth({ ...agent, enabled: true }, testResult) : null;

  return (
    <form className="flex flex-col gap-4" onSubmit={submit} noValidate aria-label={agent ? `Edit ${agent.name}` : 'Add an agent'}>
      {formError && <Banner type="danger" title={formError} />}
      <Field label="Name" error={nameError ?? undefined}>
        <Input name="agentName" maxLength={128} value={name} invalid={Boolean(nameError)} onChange={(e) => setName(e.target.value)} />
      </Field>
      <Field
        label="Agent URL"
        description="The address the dashboard server uses to reach the agent, such as http://traefik-agent:5000."
        error={urlError ?? undefined}
      >
        <Input
          name="agentUrl"
          inputMode="url"
          spellCheck={false}
          value={url}
          invalid={Boolean(urlError)}
          onChange={(e) => setUrl(e.target.value)}
        />
      </Field>
      <Field label="Description" description="Optional." error={fieldErrors.description}>
        <Input name="agentDescription" maxLength={500} value={description} onChange={(e) => setDescription(e.target.value)} />
      </Field>
      <Checkbox
        name="agentEnabled"
        label="Enabled"
        description="The dashboard reads logs from enabled agents only."
        checked={enabled}
        onCheckedChange={(checked: boolean) => setEnabled(checked)}
      />

      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 flex items-center gap-2 text-base font-semibold text-content-emphasized">
          <Icon icon={KeyRound} /> Agent token
        </legend>
        {tokenMode === 'replace' ? (
          <>
            <Field
              label={agent?.tokenSet ? 'New token' : 'Token'}
              description="The agent’s TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN. Stored on the server and never shown again."
              error={fieldErrors.token}
            >
              <Input
                name="agentToken"
                type="password"
                autoComplete="new-password"
                spellCheck={false}
                value={token}
                onChange={(e) => setToken(e.target.value)}
              />
            </Field>
            {agent && (
              <div>
                <Button
                  appearance="ghost"
                  size="small"
                  onClick={() => {
                    setToken('');
                    setTokenMode('keep');
                  }}
                >
                  {agent.tokenSet ? 'Keep the current token' : 'Cancel'}
                </Button>
              </div>
            )}
          </>
        ) : tokenMode === 'remove' ? (
          <div className="flex flex-wrap items-center gap-2">
            <p className="text-sm text-content-subtle">The stored token will be removed when you save.</p>
            <Button appearance="ghost" size="small" onClick={() => setTokenMode('keep')}>
              Keep the current token
            </Button>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            <p className="text-sm text-content-subtle">
              {agent?.tokenSet ? 'A token is stored. It is never shown here.' : 'No token is stored.'}
            </p>
            <Button appearance="secondary" size="small" onClick={() => setTokenMode('replace')}>
              {agent?.tokenSet ? 'Replace token' : 'Add a token'}
            </Button>
            {agent?.tokenSet && (
              <Button appearance="ghost" size="small" onClick={() => setTokenMode('remove')}>
                Remove token
              </Button>
            )}
          </div>
        )}
      </fieldset>

      {agent && onTestConnection && (
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <Button appearance="secondary" size="small" startIcon={PlugZap} onClick={test} disabled={testing}>
              {testing ? 'Testing…' : 'Test connection'}
            </Button>
            <span className="text-sm text-content-subtle">Tests the saved settings. Save changes first to test them.</span>
          </div>
          <div role="status" aria-live="polite">
            {testResult === 'failed' && <Banner type="danger" title="The check could not run. Try again in a moment." />}
            {testDescription && (
              <Banner type={bannerType(testDescription.tone)} title={testDescription.label}>
                {testDescription.message}
              </Banner>
            )}
          </div>
        </div>
      )}

      <div className="flex justify-end gap-2">
        <Dialog.Close render={<Button appearance="secondary">Cancel</Button>} />
        <Button appearance="primary" type="submit" disabled={busy}>
          {busy ? 'Saving…' : agent ? 'Save changes' : 'Add agent'}
        </Button>
      </div>
    </form>
  );
}

export default function AgentFormModal({ open, onOpenChange, agent, onSubmit, onTestConnection }: AgentFormModalProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <Dialog.Popup width={560}>
        <Dialog.Title>{agent ? `Edit “${agent.name}”` : 'Add an agent'}</Dialog.Title>
        <Dialog.Body>
          {open && (
            <AgentForm
              key={agent?.id ?? 'new'}
              agent={agent}
              onSubmit={onSubmit}
              onTestConnection={onTestConnection}
              onDone={() => onOpenChange(false)}
            />
          )}
        </Dialog.Body>
      </Dialog.Popup>
    </Dialog>
  );
}
