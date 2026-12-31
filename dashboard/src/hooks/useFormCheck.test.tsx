// When a message appears: on leaving a filled field, at once for text the
// field can never hold, and for every field on submit, with focus on the
// first one that is wrong.
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-react';
import { userEvent } from 'vitest/browser';
import { nameProblem, wholeNumberProblem } from '@/utils/validate';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { useFormCheck } from './useFormCheck';

const DAYS = 'Enter a whole number of days from 1 to 365.';

function Form({ onSave }: { onSave: () => void }) {
  const [name, setName] = useState('');
  const [days, setDays] = useState('');
  const [when, setWhen] = useState('');
  const check = useFormCheck({ name: nameProblem(name), days: wholeNumberProblem(days, 1, 365, 'days') });
  return (
    <form
      noValidate
      onSubmit={(event) => {
        event.preventDefault();
        if (check.passes(event.currentTarget)) onSave();
      }}
    >
      <Field label="Name" error={check.error('name')}>
        <Input {...check.field('name', name, setName)} />
      </Field>
      <Field label="Days" error={check.error('days')}>
        <Input {...check.field('days', days, setDays, /[^0-9]/)} />
      </Field>
      <Field label="When" error={check.error('when')}>
        <Input type="datetime-local" {...check.field('when', when, setWhen)} />
      </Field>
      <button type="submit">Save</button>
      <button type="button" onClick={() => check.refuse({ name: 'This name is taken.' })}>
        Refuse
      </button>
      <button type="button" onClick={check.reset}>
        Reset
      </button>
    </form>
  );
}

describe('useFormCheck', () => {
  it('says nothing about an empty form until it is sent, then focuses the first problem', async () => {
    const onSave = vi.fn();
    const screen = await render(<Form onSave={onSave} />);
    await screen.getByLabelText('Name').click();
    await userEvent.tab();
    expect(screen.getByText('Enter a name.').elements()).toHaveLength(0);

    await screen.getByRole('button', { name: 'Save' }).click();
    await expect.element(screen.getByText('Enter a name.')).toBeVisible();
    await expect.element(screen.getByText(DAYS)).toBeVisible();
    await expect.element(screen.getByLabelText('Name')).toHaveFocus();
    expect(onSave).not.toHaveBeenCalled();

    await screen.getByLabelText('Name').fill('nightly');
    expect(screen.getByText('Enter a name.').elements()).toHaveLength(0);
    await screen.getByLabelText('Days').fill('30');
    await screen.getByRole('button', { name: 'Save' }).click();
    expect(onSave).toHaveBeenCalledOnce();
  });

  it('waits until a field is left, unless the text can never be right', async () => {
    const screen = await render(<Form onSave={() => {}} />);
    await screen.getByLabelText('Days').fill('900');
    expect(screen.getByText(DAYS).elements()).toHaveLength(0);
    await userEvent.tab();
    await expect.element(screen.getByText(DAYS)).toBeVisible();

    await screen.getByRole('button', { name: 'Reset' }).click();
    expect(screen.getByText(DAYS).elements()).toHaveLength(0);
    await screen.getByLabelText('Days').fill('9x');
    await expect.element(screen.getByText(DAYS)).toBeVisible();
  });

  it('keeps the server’s refusal under its field until that field changes', async () => {
    const screen = await render(<Form onSave={() => {}} />);
    await screen.getByLabelText('Name').fill('nightly');
    await screen.getByRole('button', { name: 'Refuse' }).click();
    await expect.element(screen.getByText('This name is taken.')).toBeVisible();
    await screen.getByLabelText('Name').fill('weekly');
    expect(screen.getByText('This name is taken.').elements()).toHaveLength(0);
  });

  it('does not take a half-filled date for an empty one', async () => {
    const onSave = vi.fn();
    const screen = await render(<Form onSave={onSave} />);
    await screen.getByLabelText('Name').fill('nightly');
    await screen.getByLabelText('Days').fill('30');
    await screen.getByLabelText('When').click();
    await userEvent.keyboard('12');
    await screen.getByRole('button', { name: 'Save' }).click();
    await expect.element(screen.getByText('Enter a full date and time.')).toBeVisible();
    expect(onSave).not.toHaveBeenCalled();
  });
});
