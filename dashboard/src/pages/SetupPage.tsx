import { useState, type FormEvent } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
import { AuthLayout } from '@/components/layout/AuthLayout';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { ApiError, api, errorText, type Schemas } from '@/api/client';
import { sessionStore } from '@/utils/stores/session-store';
import { useMountEffect } from '@/hooks/useMountEffect';

const MIN_PASSWORD = 15;

type Phase = 'checking' | 'required' | 'done' | 'unreachable';

function setupError(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 401) return 'That setup token is wrong. Copy it again from the setup-token file in the dashboard’s state folder.';
    if (error.status === 409) return 'Setup is already complete. Sign in instead.';
    if ((error.status === 400 || error.status === 422) && error.field === 'password')
      return `Choose a longer password: at least ${MIN_PASSWORD} characters.`;
    if ((error.status === 400 || error.status === 422) && error.field === 'username') return 'Choose another username.';
  }
  return errorText(error);
}

/**
 * First-admin setup. The server only accepts it with the single-use setup
 * token it wrote to its state folder (T09.1), so the first visitor is never
 * an administrator by being first.
 */
export default function SetupPage() {
  const navigate = useNavigate();
  const [phase, setPhase] = useState<Phase>('checking');
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useMountEffect(() => {
    const controller = new AbortController();
    api<Schemas['SetupStatus']>('GET', '/setup', undefined, { public: true, signal: controller.signal })
      .then((status) => setPhase(status.required ? 'required' : 'done'))
      .catch((err) => {
        if (!(err instanceof DOMException)) setPhase('unreachable');
      });
    return () => controller.abort();
  });

  const tooShort = password.length > 0 && password.length < MIN_PASSWORD;
  const mismatch = confirm.length > 0 && confirm !== password;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (token.trim() === '') {
      setError('Enter the setup token.');
      return;
    }
    if (password.length < MIN_PASSWORD || confirm !== password) return;
    setBusy(true);
    setError(null);
    try {
      await api<Schemas['SetupResult']>(
        'POST',
        '/setup',
        { setupToken: token.trim(), username: username.trim(), password },
        { public: true },
      );
      sessionStore().setupCompleted();
      await navigate({ to: '/sign-in', search: { next: '/dashboard' }, replace: true });
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) setPhase('done');
      setError(setupError(err));
    } finally {
      setBusy(false);
    }
  };

  if (phase === 'checking') {
    return (
      <AuthLayout title="Set up the dashboard">
        <p role="status" className="text-content-subtle">Checking…</p>
      </AuthLayout>
    );
  }
  if (phase === 'unreachable') {
    return (
      <AuthLayout title="Set up the dashboard">
        <Banner type="danger" title="The dashboard server could not be reached. Reload the page to try again." />
      </AuthLayout>
    );
  }
  if (phase === 'done') {
    return (
      <AuthLayout title="Setup is complete" description="The first administrator already exists.">
        <Button appearance="primary" render={<Link to="/sign-in" search={{ next: '/dashboard' }} />}>
          Go to sign-in
        </Button>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout
      title="Set up the dashboard"
      description="Create the first administrator. You need the setup token the server wrote to the setup-token file in its state folder."
    >
      <form className="flex flex-col gap-4" onSubmit={submit} noValidate>
        {error && <Banner type="danger" title={error} />}
        <Field label="Setup token" description="It works once, then the server forgets it.">
          <Input
            name="setupToken"
            autoComplete="off"
            spellCheck={false}
            required
            autoFocus
            value={token}
            onChange={(event) => setToken(event.target.value)}
          />
        </Field>
        <Field label="Administrator username">
          <Input
            name="username"
            autoComplete="username"
            required
            maxLength={128}
            value={username}
            onChange={(event) => setUsername(event.target.value)}
          />
        </Field>
        <Field
          label="Password"
          description={`At least ${MIN_PASSWORD} characters.`}
          error={tooShort ? `Use at least ${MIN_PASSWORD} characters.` : undefined}
        >
          <Input
            name="password"
            type="password"
            autoComplete="new-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        </Field>
        <Field label="Confirm password" error={mismatch ? 'The passwords don’t match.' : undefined}>
          <Input
            name="confirmPassword"
            type="password"
            autoComplete="new-password"
            required
            value={confirm}
            onChange={(event) => setConfirm(event.target.value)}
          />
        </Field>
        <Button
          appearance="primary"
          type="submit"
          disabled={busy || username.trim() === '' || password.length < MIN_PASSWORD || confirm !== password}
        >
          Create administrator
        </Button>
      </form>
    </AuthLayout>
  );
}
