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
import { useFormCheck } from '@/hooks/useFormCheck';
import { useMountEffect } from '@/hooks/useMountEffect';
import { basePath, safeNext } from '@/utils/base-path';
import { recoveryCodeProblem, totpProblem, usernameProblem } from '@/utils/validate';

const REASONS: Record<string, string> = {
  expired: 'Your session ended. Sign in again to carry on.',
  'other-tab': 'You signed out in another tab.',
  'signed-out': 'You are signed out.',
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

  const signIn = useFormCheck({
    username: usernameProblem(username),
    password: password === '' ? 'Enter your password.' : null,
  });
  const secondFactor = useFormCheck({ code: useRecovery ? recoveryCodeProblem(code) : totpProblem(code) });

  useMountEffect(() => {
    const controller = new AbortController();
    api<AuthMethods>('GET', '/auth/methods', undefined, { public: true, signal: controller.signal })
      .then(setMethods)
      .catch(() => setMethods(null));
    return () => controller.abort();
  });

  const done = () => navigate({ href: next, replace: true });

  const submitPassword = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!signIn.passes(event.currentTarget)) return;
    setBusy(true);
    setError(null);
    try {
      const result = await sessionStore().signIn(username, password);
      if (result.kind === 'second-factor') {
        setChallenge(result.challenge);
        setPassword('');
        signIn.reset();
      } else {
        await done();
      }
    } catch (err) {
      setError(signInError(err));
    } finally {
      setBusy(false);
    }
  };

  const submitCode = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!secondFactor.passes(event.currentTarget)) return;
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
          <Field label={useRecovery ? 'Recovery code' : 'Authenticator code'} error={secondFactor.error('code')}>
            <Input
              name={useRecovery ? 'recoveryCode' : 'totpCode'}
              autoComplete="one-time-code"
              inputMode={useRecovery ? 'text' : 'numeric'}
              autoFocus
              required
              {...secondFactor.field('code', code, setCode, useRecovery ? undefined : /[^0-9\s]/)}
            />
          </Field>
          <Button appearance="primary" type="submit" disabled={busy}>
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
                secondFactor.reset();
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
        {notice && <Banner type={search.oidc_error ? 'warning' : 'info'} title={notice} />}
        {error && <Banner type="danger" title={error} />}
        <Field label="Username" error={signIn.error('username')}>
          <Input
            name="username"
            autoComplete="username"
            autoFocus
            required
            maxLength={128}
            {...signIn.field('username', username, setUsername)}
          />
        </Field>
        <Field label="Password" error={signIn.error('password')}>
          <Input
            name="password"
            type="password"
            autoComplete="current-password"
            required
            {...signIn.field('password', password, setPassword)}
          />
        </Field>
        <Button appearance="primary" type="submit" startIcon={LogIn} disabled={busy}>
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
