// Which loaded records relate to the dashboard's shared selection (D#184):
// the selected service, country and time bucket must all match. The log
// table highlights these rows; it never hides the others.
import type { Selection } from '@/utils/stores/selection-store';
import type { TraefikLog } from '@/utils/types';

/** A record's country code, or null when it is not known. */
export type CountryOf = (log: TraefikLog) => string | null;

/** A test for records, or null when nothing is selected. */
export function selectionMatcher(selection: Selection, countryOf: CountryOf): ((log: TraefikLog) => boolean) | null {
  const { service, country, bucket } = selection;
  if (service === null && country === null && bucket === null) return null;
  return (log) => {
    if (service !== null && log.ServiceName !== service) return false;
    if (country !== null && countryOf(log) !== country) return false;
    if (bucket !== null) {
      const t = new Date(log.StartUTC || log.StartLocal).getTime();
      if (!(t >= bucket.start && t < bucket.start + bucket.stepMs)) return false;
    }
    return true;
  };
}
