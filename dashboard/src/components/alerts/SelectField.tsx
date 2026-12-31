// A labelled native select for the alert screens' filters and choices. A
// native select keeps the browser's own keyboard handling and is announced
// with its label, which the filters need more than a custom list.
import { useId, type ReactNode } from 'react';

export interface SelectOption {
  value: string;
  label: string;
  disabled?: boolean;
}

export interface SelectFieldProps {
  label: string;
  value: string;
  options: readonly SelectOption[];
  onChange: (value: string) => void;
  description?: ReactNode;
  error?: string;
  disabled?: boolean;
  name?: string;
  className?: string;
}

export function SelectField({ label, value, options, onChange, description, error, disabled, name, className }: SelectFieldProps) {
  const id = useId();
  const describedBy = [description ? `${id}-d` : null, error ? `${id}-e` : null].filter(Boolean).join(' ') || undefined;
  return (
    <div className={className ?? 'flex flex-col gap-1'}>
      <label htmlFor={id} className="text-sm font-medium text-content-emphasized">
        {label}
      </label>
      <select
        id={id}
        name={name}
        value={value}
        disabled={disabled}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy}
        onChange={(e) => onChange(e.target.value)}
        className="h-9 rounded-lg border border-surface-border bg-surface-canvas px-3 text-sm text-content-primary focus-visible:outline-2 focus-visible:outline-offset-2 disabled:opacity-60"
      >
        {options.map((o) => (
          <option key={o.value} value={o.value} disabled={o.disabled}>
            {o.label}
          </option>
        ))}
      </select>
      {description && (
        <p id={`${id}-d`} className="text-sm text-content-subtle">
          {description}
        </p>
      )}
      {error && (
        <p id={`${id}-e`} className="text-sm text-content-danger">
          {error}
        </p>
      )}
    </div>
  );
}
