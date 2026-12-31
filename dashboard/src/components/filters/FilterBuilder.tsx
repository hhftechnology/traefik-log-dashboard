// Builds or edits one filter condition (#121): what it reads, how it
// compares, the value, and whether matching requests are hidden or are the
// only ones shown. The most common values on screen are offered with their
// counts (#54, D#55). A condition that is invalid or repeats one already on
// is refused with the reason, before it reaches the filters (#168).
import { useState, type FormEvent } from 'react';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { Token } from '@/yads/components/Token';
import { GROUP_ERROR, useFormCheck } from '@/hooks/useFormCheck';
import { SelectField } from '@/components/alerts/SelectField';
import type { FilterCondition } from '@/utils/types/filter';
import { nameProblem } from '@/utils/validate';
import {
  CONDITION_TYPE_TEXT,
  OPERATOR_TEXT,
  conditionField,
  describeCondition,
  findDuplicateCondition,
  validateCondition,
  type FacetValue,
} from '@/utils/utils/filter-utils';
import { formatNumber } from '@/utils/utils';

type ConditionType = FilterCondition['type'];
type Operator = FilterCondition['operator'];

const TEXT_OPERATORS: Operator[] = ['equals', 'not_equals', 'contains', 'starts_with', 'ends_with', 'regex'];

/** The kinds offered, in order, and the comparisons each allows. */
const BUILDER_TYPES: { type: ConditionType; operators: Operator[]; placeholder: string }[] = [
  { type: 'ip', operators: ['equals', 'not_equals'], placeholder: '203.0.113.7 or 2001:db8::/32' },
  { type: 'status', operators: ['equals', 'not_equals', 'greater_than', 'less_than'], placeholder: '404 or 5xx' },
  { type: 'response-time', operators: ['greater_than', 'less_than'], placeholder: 'Milliseconds, such as 500' },
  { type: 'service', operators: TEXT_OPERATORS, placeholder: 'web@docker' },
  { type: 'router', operators: TEXT_OPERATORS, placeholder: 'web@docker' },
  { type: 'path', operators: ['starts_with', ...TEXT_OPERATORS.filter((o) => o !== 'starts_with')], placeholder: '/health' },
  { type: 'user-agent', operators: ['contains', ...TEXT_OPERATORS.filter((o) => o !== 'contains')], placeholder: 'bot' },
  { type: 'country', operators: ['equals', 'not_equals'], placeholder: 'Two letters, such as DE' },
  { type: 'missing-route', operators: ['equals'], placeholder: '' },
];

const operatorsFor = (type: ConditionType): Operator[] =>
  BUILDER_TYPES.find((b) => b.type === type)?.operators ?? TEXT_OPERATORS;

export interface FilterBuilderProps {
  /** The conditions already on, to refuse a repeat. */
  existing: FilterCondition[];
  /** The condition being edited; a new one when absent. */
  editing?: FilterCondition | null;
  /** Most common values on screen for a kind, with counts. */
  facets?: (type: ConditionType) => FacetValue[];
  onSubmit: (condition: FilterCondition) => void;
  onCancel?: () => void;
  newId?: () => string;
}

export default function FilterBuilder({
  existing,
  editing = null,
  facets,
  onSubmit,
  onCancel,
  newId = () => `cond-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
}: FilterBuilderProps) {
  const [mode, setMode] = useState<'exclude' | 'include'>(editing?.mode ?? 'exclude');
  const [type, setType] = useState<ConditionType>(editing?.type ?? 'status');
  const [operator, setOperator] = useState<Operator>(editing?.operator ?? operatorsFor(editing?.type ?? 'status')[0]);
  const [value, setValue] = useState(editing?.value ?? '');
  const [name, setName] = useState(editing?.name ?? '');
  const [id] = useState(() => editing?.id ?? newId());

  // A kind this builder doesn't offer (an older custom condition) stays editable.
  const types = BUILDER_TYPES.some((b) => b.type === type)
    ? BUILDER_TYPES
    : [...BUILDER_TYPES, { type, operators: TEXT_OPERATORS, placeholder: '' }];
  const operators = operatorsFor(type);
  const placeholder = types.find((b) => b.type === type)?.placeholder ?? '';
  const needsValue = type !== 'missing-route';
  const suggestions = needsValue && facets ? facets(type).slice(0, 8) : [];

  // A typed condition reads its own field; an older custom one keeps its field.
  const field = editing && editing.type === type ? conditionField(editing) : conditionField({ type, field: '' });
  const draft: FilterCondition = {
    id,
    name: '',
    enabled: editing?.enabled ?? true,
    type,
    operator: needsValue ? operator : 'equals',
    field,
    value: needsValue ? value.trim() : '',
    description: editing?.description,
    mode,
  };
  const repeat = findDuplicateCondition(existing, draft, editing?.id);
  const check = useFormCheck({
    value: validateCondition(draft) ?? (repeat ? `This filter is already on: ${describeCondition(repeat)}.` : null),
    name: name.trim() === '' ? null : nameProblem(name),
  });

  const chooseType = (next: ConditionType) => {
    setType(next);
    if (!operatorsFor(next).includes(operator)) setOperator(operatorsFor(next)[0]);
    check.reset();
  };

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!check.passes(event.currentTarget)) return;
    onSubmit({ ...draft, id: editing ? id : newId(), name: name.trim() || describeCondition(draft) });
    if (!editing) {
      check.reset();
      setValue('');
      setName('');
    }
  };

  return (
    <form
      onSubmit={submit}
      noValidate
      aria-label={editing ? 'Edit filter' : 'Add a filter'}
      className="grid grid-cols-1 gap-3 md:grid-cols-4"
    >
      <SelectField
        label="Matching requests"
        value={mode}
        options={[
          { value: 'exclude', label: 'Hide them' },
          { value: 'include', label: 'Show only them' },
        ]}
        onChange={(v) => setMode(v === 'include' ? 'include' : 'exclude')}
      />
      <SelectField
        label="Filter by"
        value={type}
        options={types.map((b) => ({ value: b.type, label: CONDITION_TYPE_TEXT[b.type] }))}
        onChange={(v) => chooseType(v as ConditionType)}
      />
      {needsValue && (
        <>
          <SelectField
            label="Comparison"
            value={operator}
            options={operators.map((o) => ({ value: o, label: OPERATOR_TEXT[o] }))}
            onChange={(v) => setOperator(v as Operator)}
          />
          <Field label="Value" error={check.error('value')}>
            <Input placeholder={placeholder} {...check.field('value', value, setValue)} />
          </Field>
        </>
      )}
      {suggestions.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 md:col-span-4" role="group" aria-label="Common values on screen">
          <span className="text-xs text-content-subtle">On screen:</span>
          {suggestions.map((s) => (
            <Token
              key={s.value}
              size="small"
              onClick={() => setValue(s.value)}
            >
              {`${s.value} · ${formatNumber(s.count)} requests`}
            </Token>
          ))}
        </div>
      )}
      <Field label="Name" description="Optional; the filter describes itself otherwise." className="md:col-span-2" error={check.error('name')}>
        <Input maxLength={128} {...check.field('name', name, setName)} />
      </Field>
      {!needsValue && check.error('value') && (
        <p {...GROUP_ERROR} className="text-sm text-content-danger italic outline-none md:col-span-4">
          {check.error('value')}
        </p>
      )}
      <div className="flex items-end gap-2 md:col-span-2">
        <Button type="submit" size="small">
          {editing ? 'Save filter' : 'Add filter'}
        </Button>
        {onCancel && (
          <Button type="button" appearance="secondary" size="small" onClick={onCancel}>
            Cancel
          </Button>
        )}
      </div>
    </form>
  );
}
