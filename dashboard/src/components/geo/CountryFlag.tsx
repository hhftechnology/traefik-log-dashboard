// A country's flag before its name. The flag is decoration: it is hidden from
// screen readers and the text beside it carries the meaning. A thin ring in
// the text color keeps white flags visible on a light page and dark flags on
// a dark one. A place with no country (private, unknown, several countries)
// gets a plain globe of the same width, so the names stay in line.
//
// The code must already be an upper-case ISO 3166-1 alpha-2 code from the
// data layer; a name is never turned into a code.
//
// With features.countryOutlines on (T18.4), the country's outline is drawn in
// the flag's place.
import type { ReactNode } from 'react';
import { Globe } from 'lucide-react';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { Icon } from '@/yads/components/Icon';
import { cn } from '@/yads/lib/cn';
import CountryOutline from './CountryOutline';
import { useFlagUrl } from './flags';

export interface CountryFlagProps {
  code: string | null | undefined;
  /** 16px wide, for a button's icon slot; 20px otherwise. */
  small?: boolean;
}

function Flag({ code, small = false }: CountryFlagProps) {
  const url = useFlagUrl(code);
  const known = typeof code === 'string' && /^[A-Z]{2}$/.test(code);
  return (
    <span aria-hidden="true" className={cn('inline-flex shrink-0 items-center justify-center', small ? 'w-4' : 'w-5')} data-testid="country-flag" data-code={known ? code : undefined}>
      {url ? (
        <img src={url} alt="" draggable={false} className={cn('rounded-xs object-cover ring-1 ring-content-primary/20', small ? 'h-2.75 w-4' : 'h-3.5 w-5')} />
      ) : (
        !known && <Icon icon={Globe} size="small" className="text-content-subtle" />
      )}
    </span>
  );
}

export default function CountryFlag(props: CountryFlagProps) {
  const { countryOutlines } = useConfig().config;
  return countryOutlines ? <CountryOutline code={props.code} /> : <Flag {...props} />;
}

/** The flag and the text it belongs to, on one line. */
export function CountryLabel({ code, children, className }: { code: string | null | undefined; children: ReactNode; className?: string }) {
  return (
    <span className={cn('inline-flex min-w-0 max-w-full items-center gap-2', className)}>
      <CountryFlag code={code} />
      <span className="min-w-0 truncate">{children}</span>
    </span>
  );
}
