// When a form says what is wrong. A field's problem shows once the person
// has left it, or has typed something it can never hold; every problem shows
// when they press the form's button, and the first field with one is focused.
// From then on messages follow the typing. The button is never disabled for
// a problem, because a disabled button can't say why.
import { useState, type ChangeEvent, type FocusEvent } from 'react';
import { flushSync } from 'react-dom';
import type { Problem } from '@/utils/validate';

/** Put on a message that belongs to a group of controls rather than to one. */
export const GROUP_ERROR = { 'data-form-error': '', tabIndex: -1, role: 'alert' } as const;

type FieldElement = HTMLInputElement | HTMLTextAreaElement;

/** A date field that is only partly filled in reports an empty value, so ask the browser. */
const PARTIAL = 'Enter a full date and time.';

export interface FormCheck {
  /** What to say under this field now. */
  error: (key: string) => string | undefined;
  /** Props for a text input. `never` matches text this field can't hold, shown at once. */
  field: (
    key: string,
    value: string,
    set: (value: string) => void,
    never?: RegExp,
  ) => {
    value: string;
    invalid: boolean;
    'data-field': string;
    onChange: (event: ChangeEvent<FieldElement>) => void;
    onBlur: (event: FocusEvent<FieldElement>) => void;
  };
  /** Shows every problem and focuses the first; true when there is none. */
  passes: (form: HTMLElement | null) => boolean;
  /** Puts the server's refusal under the field it names, until it is edited. */
  refuse: (errors: Record<string, string>) => void;
  /** A field without a text input changed. */
  changed: (key: string) => void;
  /** Starts over, as for an empty form. */
  reset: () => void;
}

export function useFormCheck(problems: Record<string, Problem | undefined>): FormCheck {
  const [all, setAll] = useState(false);
  const [shown, setShown] = useState<Record<string, true>>({});
  const [refused, setRefused] = useState<Record<string, string>>({});
  const [partial, setPartial] = useState<readonly string[]>([]);

  const error = (key: string): string | undefined =>
    (partial.includes(key) ? PARTIAL : (all || shown[key]) && problems[key] ? problems[key] : refused[key]) || undefined;

  const show = (key: string) => setShown((now) => (now[key] ? now : { ...now, [key]: true }));
  const changed = (key: string) =>
    setRefused((now) => (key in now ? Object.fromEntries(Object.entries(now).filter(([k]) => k !== key)) : now));

  return {
    error,
    changed,
    field: (key, value, set, never) => ({
      value,
      invalid: Boolean(error(key)),
      'data-field': key,
      onChange: (event) => {
        set(event.target.value);
        changed(key);
        setPartial((now) => (now.includes(key) ? now.filter((k) => k !== key) : now));
        if (never?.test(event.target.value)) show(key);
      },
      onBlur: (event) => {
        // An empty field is only a problem once the form is sent. Leaving for
        // a button must not add a line that moves the button away mid-press.
        if (event.relatedTarget instanceof HTMLButtonElement) return;
        if (event.target.validity.badInput) setPartial((now) => (now.includes(key) ? now : [...now, key]));
        if (event.target.value === '') return;
        show(key);
      },
    }),
    passes: (form) => {
      const unfinished = [...(form?.querySelectorAll<HTMLInputElement>('input[data-field]') ?? [])]
        .filter((input) => input.validity.badInput)
        .map((input) => input.dataset.field ?? '');
      const ok = unfinished.length === 0 && Object.values(problems).every((problem) => !problem);
      flushSync(() => {
        setPartial(unfinished);
        setAll(!ok);
        setRefused({});
      });
      if (!ok) form?.querySelector<HTMLElement>('[aria-invalid="true"], [data-form-error]')?.focus();
      return ok;
    },
    refuse: setRefused,
    reset: () => {
      setAll(false);
      setShown({});
      setRefused({});
      setPartial([]);
    },
  };
}
