// Builds or edits one filter condition (#121): what it reads, how it
// compares, the value, and whether matching requests are hidden or are the
// only ones shown. The most common values on screen are offered with their
// counts (#54, D#55). A condition that is invalid or repeats one already on
// is refused with the reason, before it reaches the filters (#168).
import { useState, type FormEvent } from 'react';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { Select } from '@/yads/components/Select';
import { Token } from '@/yads/components/Token';
import type { FilterCondition } from '@/utils/types/filter';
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
  const [error, setError] = useState<string | null>(null);

  // A kind this builder doesn't offer (an older custom condition) stays editable.
  const types = BUILDER_TYPES.some((b) => b.type === type)
    ? BUILDER_TYPES
    : [...BUILDER_TYPES, { type, operators: TEXT_OPERATORS, placeholder: '' }];
  const operators = operatorsFor(type);
  const placeholder = types.find((b) => b.type === type)?.placeholder ?? '';
  const needsValue = type !== 'missing-route';
  const suggestions = needsValue && facets ? facets(type).slice(0, 8) : [];

  const chooseType = (next: ConditionType) => {
    setType(next);
    if (!operatorsFor(next).includes(operator)) setOperator(operatorsFor(next)[0]);
    setError(null);
  };

  const submit = (event: FormEvent) => {
    event.preventDefault();
    // A typed condition reads its own field; an older custom one keeps its field.
    const field = editing && editing.type === type ? conditionField(editing) : conditionField({ type, field: '' });
    const draft: FilterCondition = {
      id: editing?.id ?? newId(),
      name: '',
      enabled: editing?.enabled ?? true,
      type,
      operator: needsValue ? operator : 'equals',
      field,
      value: needsValue ? value.trim() : '',
      description: editing?.description,
      mode,
    };
    const invalid = validateCondition(draft);
    if (invalid) {
      setError(invalid);
      return;
    }
    const repeat = findDuplicateCondition(existing, draft, editing?.id);
    if (repeat) {
      setError(`This filter is already on: ${describeCondition(repeat)}.`);
      return;
    }
    setError(null);
    onSubmit({ ...draft, name: name.trim() || describeCondition(draft) });
    if (!editing) {
      setValue('');
      setName('');
    }
  };

  return (
    <form
      onSubmit={submit}
      aria-label={editing ? 'Edit filter' : 'Add a filter'}
      className="grid grid-cols-1 gap-3 md:grid-cols-4"
    >
      <div className="flex flex-col gap-1">
        <span className="text-sm font-semibold text-foreground">Matching requests</span>
        <Select
          aria-label="Matching requests"
          value={mode}
          onValueChange={(v) => setMode(v === 'include' ? 'include' : 'exclude')}
        >
          <Select.Item value="exclude">Hide them</Select.Item>
          <Select.Item value="include">Show only them</Select.Item>
        </Select>
      </div>
      <div className="flex flex-col gap-1">
        <span className="text-sm font-semibold text-foreground">Filter by</span>
        <Select
          aria-label="Filter by"
          value={type}
          onValueChange={(v) => {
            if (typeof v === 'string') chooseType(v as ConditionType);
          }}
        >
          {types.map((b) => (
            <Select.Item key={b.type} value={b.type}>
              {CONDITION_TYPE_TEXT[b.type]}
            </Select.Item>
          ))}
        </Select>
      </div>
      {needsValue && (
        <>
          <div className="flex flex-col gap-1">
            <span className="text-sm font-semibold text-foreground">Comparison</span>
            <Select
              aria-label="Comparison"
              value={operator}
              onValueChange={(v) => {
                if (typeof v === 'string') setOperator(v as Operator);
              }}
            >
              {operators.map((o) => (
                <Select.Item key={o} value={o}>
                  {OPERATOR_TEXT[o]}
                </Select.Item>
              ))}
            </Select>
          </div>
          <Field label="Value" error={error ?? undefined}>
            <Input
              value={value}
              placeholder={placeholder}
              onChange={(event: { target: { value: string } }) => {
                setValue(event.target.value);
                setError(null);
              }}
            />
          </Field>
        </>
      )}
      {suggestions.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 md:col-span-4" role="group" aria-label="Common values on screen">
          <span className="text-xs text-muted-foreground">On screen:</span>
          {suggestions.map((s) => (
            <Token
              key={s.value}
              size="small"
              onClick={() => {
                setValue(s.value);
                setError(null);
              }}
              aria-label={`Use ${s.value}, ${formatNumber(s.count)} requests`}
            >
              {`${s.value} · ${formatNumber(s.count)}`}
            </Token>
          ))}
        </div>
      )}
      <Field label="Name" description="Optional; the filter describes itself otherwise." className="md:col-span-2">
        <Input value={name} onChange={(event: { target: { value: string } }) => setName(event.target.value)} />
      </Field>
      {!needsValue && error && (
        <p role="alert" className="text-sm text-destructive md:col-span-4">
          {error}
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
