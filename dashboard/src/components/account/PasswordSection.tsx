import { useState, type FormEvent } from 'react';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { ApiError, api, errorText } from '@/api/client';
import { useFormCheck } from '@/hooks/useFormCheck';
import { toast } from '@/utils/toast';
import { confirmProblem, newPasswordProblem } from '@/utils/validate';
import { AccountSection } from './AccountSection';

export function PasswordSection({ minLength = 8, onChanged }: { minLength?: number; onChanged?: () => void }) {
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const check = useFormCheck({
    current: current === '' ? 'Enter your current password.' : null,
    next:
      newPasswordProblem(next, minLength) ??
      (next === current ? 'Choose a password that differs from your current one.' : null),
    confirm: confirmProblem(confirm, next),
  });

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!check.passes(event.currentTarget)) return;
    setBusy(true);
    setError(null);
    try {
      await api('POST', '/me/password', { currentPassword: current, newPassword: next });
      setCurrent('');
      setNext('');
      setConfirm('');
      check.reset();
      toast.success('Password changed', { description: 'Your other devices were signed out.' });
      onChanged?.();
    } catch (err) {
      if (err instanceof ApiError && err.status === 422 && err.field === 'currentPassword') {
        check.refuse({ current: 'Your current password is wrong.' });
      } else if (err instanceof ApiError && err.status === 422 && err.field === 'newPassword') {
        check.refuse({ next: err.message || `Choose a password of at least ${minLength} characters.` });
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
        <Field label="Current password" error={check.error('current')}>
          <Input
            name="currentPassword"
            type="password"
            autoComplete="current-password"
            {...check.field('current', current, setCurrent)}
          />
        </Field>
        <Field
          label="New password"
          description="At least 15 characters, or 8 once two-step sign-in is on."
          error={check.error('next')}
        >
          <Input
            name="newPassword"
            type="password"
            autoComplete="new-password"
            {...check.field('next', next, setNext)}
          />
        </Field>
        <Field label="Confirm new password" error={check.error('confirm')}>
          <Input
            name="confirmPassword"
            type="password"
            autoComplete="new-password"
            {...check.field('confirm', confirm, setConfirm)}
          />
        </Field>
        <div>
          <Button appearance="primary" type="submit" disabled={busy}>
            Change password
          </Button>
        </div>
      </form>
    </AccountSection>
  );
}
