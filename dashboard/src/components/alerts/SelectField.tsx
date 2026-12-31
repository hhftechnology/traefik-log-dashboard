// A labelled YADS Select for the alert screens' filters and choices.
import type { ReactNode } from 'react';
import { Field } from '@/yads/components/Field';
import { Select } from '@/yads/components/Select';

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
  return (
    <Field label={label} description={description} error={error} disabled={disabled} nativeLabel={false} className={className}>
      <Select name={name} value={value} disabled={disabled} onValueChange={(next) => onChange(String(next))}>
        {options.map((o) => (
          <Select.Item key={o.value} value={o.value} disabled={o.disabled}>
            {o.label}
          </Select.Item>
        ))}
      </Select>
    </Field>
  );
}
