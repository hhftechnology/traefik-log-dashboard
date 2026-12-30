import { useState, type FormEvent } from 'react';
import { useNavigate, useSearch } from '@tanstack/react-router';
import { KeyRound, LogIn } from 'lucide-react';
import { AuthLayout } from '@/components/layout/AuthLayout';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { Divider } from '@/yads/components/Divider';
import { ApiError, api, apiUrl, errorText, type AuthMethods, type SignInChallenge } from '@/api/client';
import { sessionStore } from '@/utils/stores/session-store';
import { useSession } from '@/hooks/useSession';
import { useMountEffect } from '@/hooks/useMountEffect';
import { basePath, safeNext } from '@/utils/base-path';

const REASONS: Record<string, string> = {
  expired: 'Your session ended. Sign in again to carry on.',
  'other-tab': 'You signed out in another tab.',
  'signed-out': 'You are signed out.',
  'sign-out-failed': 'The server didn’t confirm your sign-out.',
};

// The same words for a wrong password and an unknown user, so the page never
// says whether an account exists.
const WRONG_CREDENTIALS = 'That username and password don’t match an account.';

function signInError(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.code === 'second_factor_invalid') return 'That code didn’t work. Check your authenticator and try again.';
    if (error.code === 'sign_in_expired') return 'The sign-in took too long. Enter your password again.';
    if (error.status === 401 || error.status === 400) return WRONG_CREDENTIALS;
  }
  return errorText(error);
}

export default function SignInPage() {
  const search = useSearch({ from: '/sign-in' });
  const navigate = useNavigate();
  const { reason } = useSession();
  const next = safeNext(search.next);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');
  const [useRecovery, setUseRecovery] = useState(false);
  const [challenge, setChallenge] = useState<SignInChallenge | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [methods, setMethods] = useState<AuthMethods | null>(null);

  useMountEffect(() => {
    const controller = new AbortController();
    api<AuthMethods>('GET', '/auth/methods', undefined, { public: true, signal: controller.signal })
      .then(setMethods)
      .catch(() => setMethods(null));
    return () => controller.abort();
  });

  const signOutFailed = reason === 'sign-out-failed' && !search.oidc_error;
  const retrySignOut = async () => {
    setBusy(true);
    try {
      await sessionStore().signOut();
    } finally {
      setBusy(false);
    }
  };

  const done = () => navigate({ href: next, replace: true });

  const submitPassword = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const result = await sessionStore().signIn(username, password);
      if (result.kind === 'second-factor') {
        setChallenge(result.challenge);
        setPassword('');
      } else {
        await done();
      }
    } catch (err) {
      setError(signInError(err));
    } finally {
      setBusy(false);
    }
  };

  const submitCode = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await sessionStore().completeSecondFactor(
        useRecovery ? { recoveryCode: code.trim() } : { totpCode: code.replace(/\s/g, '') },
      );
      await done();
    } catch (err) {
      if (err instanceof ApiError && err.code === 'sign_in_expired') setChallenge(null);
      setError(signInError(err));
      setCode('');
    } finally {
      setBusy(false);
    }
  };

  // The provider sends the browser back here: success lands signed in and
  // the route moves on to `next`; a refusal comes back with oidc_error.
  const oidcHref = apiUrl(
    `/auth/oidc/start?returnTo=${encodeURIComponent(`${basePath()}/sign-in?next=${encodeURIComponent(next)}`)}`,
  );
  const notice = search.oidc_error
    ? 'Single sign-on didn’t finish. Try again, or use your username and password.'
    : reason
      ? REASONS[reason]
      : null;

  if (challenge) {
    const recoveryAllowed = challenge.methods.includes('recoveryCode');
    return (
      <AuthLayout
        title="Enter your code"
        description={useRecovery ? 'Enter one of your unused recovery codes.' : 'Open your authenticator app and enter the 6-digit code.'}
      >
        <form className="flex flex-col gap-4" onSubmit={submitCode} noValidate>
          {error && <Banner type="danger" title={error} />}
          <Field label={useRecovery ? 'Recovery code' : 'Authenticator code'}>
            <Input
              name={useRecovery ? 'recoveryCode' : 'totpCode'}
              autoComplete="one-time-code"
              inputMode={useRecovery ? 'text' : 'numeric'}
              autoFocus
              required
              value={code}
              onChange={(event) => setCode(event.target.value)}
            />
          </Field>
          <Button appearance="primary" type="submit" disabled={busy || code.trim() === ''}>
            Verify
          </Button>
          {recoveryAllowed && (
            <Button
              appearance="ghost"
              type="button"
              onClick={() => {
                setUseRecovery(!useRecovery);
                setCode('');
                setError(null);
              }}
            >
              {useRecovery ? 'Use my authenticator instead' : 'Use a recovery code'}
            </Button>
          )}
        </form>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout title="Sign in" description="Sign in to see your Traefik traffic.">
      <form className="flex flex-col gap-4" onSubmit={submitPassword} noValidate>
        {notice && (
          <Banner
            type={search.oidc_error || signOutFailed ? 'warning' : 'info'}
            title={notice}
            action={
              signOutFailed ? (
                <Button size="small" type="button" onClick={() => void retrySignOut()} disabled={busy}>
                  Try again
                </Button>
              ) : undefined
            }
          >
            {signOutFailed
              ? 'Your data is gone from this page, but reloading may sign you back in. Try again before you leave this device.'
              : undefined}
          </Banner>
        )}
        {error && <Banner type="danger" title={error} />}
        <Field label="Username">
          <Input
            name="username"
            autoComplete="username"
            autoFocus
            required
            value={username}
            onChange={(event) => setUsername(event.target.value)}
          />
        </Field>
        <Field label="Password">
          <Input
            name="password"
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        </Field>
        <Button appearance="primary" type="submit" startIcon={LogIn} disabled={busy || username === '' || password === ''}>
          Sign in
        </Button>
      </form>
      {methods?.oidc.enabled && (
        <>
          <Divider />
          {methods.oidc.available ? (
            <Button appearance="secondary" startIcon={KeyRound} href={oidcHref}>
              Sign in with single sign-on
            </Button>
          ) : (
            <p className="text-sm text-content-subtle">
              Single sign-on is set up but its provider can’t be reached right now. Use your username and password.
            </p>
          )}
        </>
      )}
    </AuthLayout>
  );
}
