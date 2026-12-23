import { useState, type FormEvent } from 'react';
import { ShieldCheck } from 'lucide-react';
import { Badge } from '@/yads/components/Badge';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { ApiError, api, errorText, type Schemas, type TotpEnrollment, type TotpStatus } from '@/api/client';
import { useApiResource } from '@/hooks/useApiResource';
import { toast } from '@/utils/toast';
import { AccountSection } from './AccountSection';
import { formatWhen } from './format';
import { CopyButton } from './CopyButton';

type Step = 'idle' | 'password' | 'scan' | 'codes' | 'disable' | 'regenerate';

function codeError(err: unknown): string {
  if (err instanceof ApiError && err.status === 422) {
    if (err.field === 'password') return 'Your password is wrong.';
    return 'That code didn’t work. Check your authenticator and try again.';
  }
  return errorText(err);
}

function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  return (
    <div className="flex flex-col gap-3">
      <Banner type="warning" title="Save these recovery codes now.">
        Each one signs you in once if you lose your authenticator. They are shown only this once.
      </Banner>
      <ol data-testid="recovery-codes" className="grid grid-cols-2 gap-1 font-mono text-sm">
        {codes.map((code) => (
          <li key={code}>{code}</li>
        ))}
      </ol>
      <div className="flex gap-2">
        <CopyButton value={codes.join('\n')} label="Copy codes" />
        <Button appearance="primary" size="small" onClick={onDone}>
          I saved them
        </Button>
      </div>
    </div>
  );
}

/** Two-step sign-in with an authenticator app (T09.3). */
export function TotpSection() {
  const status = useApiResource((signal) => api<TotpStatus>('GET', '/me/totp', undefined, { signal }));
  const [step, setStep] = useState<Step>('idle');
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');
  const [enrollment, setEnrollment] = useState<TotpEnrollment | null>(null);
  const [codes, setCodes] = useState<string[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const reset = () => {
    setStep('idle');
    setPassword('');
    setCode('');
    setEnrollment(null);
    setError(null);
  };

  const run = async (action: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await action();
    } catch (err) {
      setError(codeError(err));
    } finally {
      setBusy(false);
    }
  };

  const start = (event: FormEvent) => {
    event.preventDefault();
    void run(async () => {
      setEnrollment(await api<TotpEnrollment>('POST', '/me/totp', { password }));
      setPassword('');
      setStep('scan');
    });
  };

  const confirm = (event: FormEvent) => {
    event.preventDefault();
    void run(async () => {
      const result = await api<Schemas['RecoveryCodes']>('POST', '/me/totp/confirm', { totpCode: code.trim() });
      setEnrollment(null);
      setCode('');
      setCodes(result.codes);
      setStep('codes');
      toast.success('Two-step sign-in is on');
      await status.reload();
    });
  };

  const disable = (event: FormEvent) => {
    event.preventDefault();
    const trimmed = code.trim();
    void run(async () => {
      await api('POST', '/me/totp/disable', {
        password,
        ...(/^\d{6}$/.test(trimmed) ? { totpCode: trimmed } : { recoveryCode: trimmed }),
      });
      reset();
      toast.success('Two-step sign-in is off');
      await status.reload();
    });
  };

  const regenerate = (event: FormEvent) => {
    event.preventDefault();
    void run(async () => {
      const result = await api<Schemas['RecoveryCodes']>('POST', '/me/recovery-codes', { totpCode: code.trim() });
      setCode('');
      setCodes(result.codes);
      setStep('codes');
      await status.reload();
    });
  };

  const current = status.data;
  const badge = current?.enabled ? <Badge color="green" startIcon={ShieldCheck}>On</Badge> : <Badge color="neutral">Off</Badge>;

  const codeField = (label: string, description?: string) => (
    <Field label={label} description={description}>
      <Input
        name="totpCode"
        autoComplete="one-time-code"
        inputMode="numeric"
        value={code}
        onChange={(event) => setCode(event.target.value)}
      />
    </Field>
  );
  const passwordField = (
    <Field label="Current password">
      <Input
        name="password"
        type="password"
        autoComplete="current-password"
        value={password}
        onChange={(event) => setPassword(event.target.value)}
      />
    </Field>
  );
  const actions = (label: string, disabled: boolean) => (
    <div className="flex gap-2">
      <Button appearance="primary" type="submit" disabled={busy || disabled}>
        {label}
      </Button>
      <Button appearance="secondary" type="button" onClick={reset}>
        Cancel
      </Button>
    </div>
  );

  let body: React.ReactNode;
  if (status.error) {
    body = <Banner type="danger" title="Couldn’t load two-step sign-in">{errorText(status.error)}</Banner>;
  } else if (step === 'codes' && codes) {
    body = <RecoveryCodes codes={codes} onDone={() => { setCodes(null); reset(); }} />;
  } else if (step === 'password') {
    body = (
      <form className="flex max-w-md flex-col gap-4" onSubmit={start} noValidate>
        {passwordField}
        {actions('Continue', password === '')}
      </form>
    );
  } else if (step === 'scan' && enrollment) {
    body = (
      <form className="flex max-w-md flex-col gap-4" onSubmit={confirm} noValidate>
        <p className="text-sm text-content-subtle">
          In your authenticator app, add an account with this key, or open the setup link on this device. Then enter the
          6-digit code it shows. The key is shown only now.
        </p>
        <div className="flex items-center gap-2">
          <code className="min-w-0 flex-1 break-all rounded-button bg-surface-canvas-overlay p-2 font-mono text-sm">
            {enrollment.secret.replace(/(.{4})/g, '$1 ').trim()}
          </code>
          <CopyButton value={enrollment.secret} label="Copy key" />
        </div>
        <a className="text-sm text-content-link underline" href={enrollment.otpauthUri}>
          Open in an authenticator app on this device
        </a>
        {codeField('Code from your app')}
        {actions('Turn on', !/^\d{6}$/.test(code.trim()))}
      </form>
    );
  } else if (step === 'disable') {
    body = (
      <form className="flex max-w-md flex-col gap-4" onSubmit={disable} noValidate>
        {passwordField}
        {codeField('Authenticator or recovery code')}
        {actions('Turn off', password === '' || code.trim() === '')}
      </form>
    );
  } else if (step === 'regenerate') {
    body = (
      <form className="flex max-w-md flex-col gap-4" onSubmit={regenerate} noValidate>
        <p className="text-sm text-content-subtle">New codes replace your old ones, which stop working.</p>
        {codeField('Code from your app')}
        {actions('Make new codes', !/^\d{6}$/.test(code.trim()))}
      </form>
    );
  } else if (current?.enabled) {
    body = (
      <div className="flex flex-col gap-3">
        <p className="text-sm text-content-subtle">
          On since {formatWhen(current.confirmedAt)}. {current.recoveryCodesRemaining} unused recovery
          {current.recoveryCodesRemaining === 1 ? ' code' : ' codes'} left.
        </p>
        <div className="flex flex-wrap gap-2">
          <Button appearance="secondary" onClick={() => setStep('regenerate')}>New recovery codes</Button>
          <Button appearance="secondary" onClick={() => setStep('password')}>Change authenticator</Button>
          <Button appearance="destructive" onClick={() => setStep('disable')}>Turn off</Button>
        </div>
      </div>
    );
  } else {
    body = (
      <div>
        <Button appearance="primary" onClick={() => setStep('password')} disabled={status.loading}>
          Turn on two-step sign-in
        </Button>
      </div>
    );
  }

  return (
    <AccountSection
      id="totp"
      title="Two-step sign-in"
      description="Ask for a code from an authenticator app after your password."
      action={current ? badge : null}
    >
      {error && <Banner type="danger" title={error} />}
      {body}
    </AccountSection>
  );
}
