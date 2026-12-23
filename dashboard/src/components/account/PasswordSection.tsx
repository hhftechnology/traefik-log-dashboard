import { useState, type FormEvent } from 'react';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { ApiError, api, errorText } from '@/api/client';
import { toast } from '@/utils/toast';
import { AccountSection } from './AccountSection';

export function PasswordSection({ minLength = 8, onChanged }: { minLength?: number; onChanged?: () => void }) {
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const tooShort = next.length > 0 && next.length < minLength;
  const mismatch = confirm.length > 0 && confirm !== next;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (next.length < minLength || confirm !== next || current === '') return;
    setBusy(true);
    setError(null);
    try {
      await api('POST', '/me/password', { currentPassword: current, newPassword: next });
      setCurrent('');
      setNext('');
      setConfirm('');
      toast.success('Password changed', { description: 'Your other devices were signed out.' });
      onChanged?.();
    } catch (err) {
      if (err instanceof ApiError && err.status === 422 && err.field === 'currentPassword') {
        setError('Your current password is wrong.');
      } else if (err instanceof ApiError && err.status === 422 && err.field === 'newPassword') {
        setError(err.message || `Choose a password of at least ${minLength} characters.`);
      } else {
        setError(errorText(err));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <AccountSection
      id="password"
      title="Password"
      description="Changing it signs out your other devices. This device stays signed in."
    >
      <form className="flex max-w-md flex-col gap-4" onSubmit={submit} noValidate>
        {error && <Banner type="danger" title={error} />}
        <Field label="Current password">
          <Input
            name="currentPassword"
            type="password"
            autoComplete="current-password"
            value={current}
            onChange={(event) => setCurrent(event.target.value)}
          />
        </Field>
        <Field
          label="New password"
          description="At least 15 characters, or 8 once two-step sign-in is on."
          error={tooShort ? `Use at least ${minLength} characters.` : undefined}
        >
          <Input
            name="newPassword"
            type="password"
            autoComplete="new-password"
            value={next}
            onChange={(event) => setNext(event.target.value)}
          />
        </Field>
        <Field label="Confirm new password" error={mismatch ? 'The passwords don’t match.' : undefined}>
          <Input
            name="confirmPassword"
            type="password"
            autoComplete="new-password"
            value={confirm}
            onChange={(event) => setConfirm(event.target.value)}
          />
        </Field>
        <div>
          <Button
            appearance="primary"
            type="submit"
            disabled={busy || current === '' || next.length < minLength || confirm !== next}
          >
            Change password
          </Button>
        </div>
      </form>
    </AccountSection>
  );
}
