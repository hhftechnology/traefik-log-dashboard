// The filters that are on, one chip each, removable by mouse or keyboard
// (Tab to a chip's remove button, then Enter or Space). An "only" filter and a
// "hide" filter read differently, so the chip's text says which it is.
import { Filter } from 'lucide-react';
import { Button } from '@/yads/components/Button';
import { Token } from '@/yads/components/Token';
import type { FilterCondition } from '@/utils/types/filter';
import { describeCondition } from '@/utils/utils/filter-utils';

export interface FilterChipsProps {
  conditions: FilterCondition[];
  hiddenServices?: string[];
  onRemoveCondition: (id: string) => void;
  onRemoveService?: (service: string) => void;
  /** Removes every chip shown. */
  onClear?: () => void;
}

export default function FilterChips({
  conditions,
  hiddenServices = [],
  onRemoveCondition,
  onRemoveService,
  onClear,
}: FilterChipsProps) {
  const active = conditions.filter((c) => c.enabled);
  if (active.length === 0 && hiddenServices.length === 0) {
    return <p className="text-sm text-muted-foreground">No filters on: every loaded request is shown.</p>;
  }
  return (
    <div className="flex flex-wrap items-center gap-2">
      <div className="flex flex-wrap items-center gap-2" role="list" aria-label="Filters on">
        {active.map((condition) => {
          const text = describeCondition(condition);
          return (
            <span role="listitem" key={condition.id}>
              <Token
                startIcon={Filter}
                onRemove={() => onRemoveCondition(condition.id)}
                removeLabel={`Remove filter ${text}`}
                title={condition.name || text}
              >
                {text}
              </Token>
            </span>
          );
        })}
        {hiddenServices.map((service) => (
          <span role="listitem" key={`service:${service}`}>
            <Token
              startIcon={Filter}
              onRemove={onRemoveService ? () => onRemoveService(service) : undefined}
              removeLabel={`Show service ${service} again`}
            >
              {`Hidden service: ${service}`}
            </Token>
          </span>
        ))}
      </div>
      {onClear && (
        <Button appearance="ghost" size="small" onClick={onClear}>
          Clear all
        </Button>
      )}
    </div>
  );
}
