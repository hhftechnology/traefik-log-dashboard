// The user's saved filter sets: save the filters that are on under a name,
// apply a set, update it with the current filters, rename it, make it the
// default that applies at sign-in, and delete it. Sets are kept per user in
// this browser until the API has a resource for them.
import { useState, useSyncExternalStore, type FormEvent } from 'react';
import { Badge } from '@/yads/components/Badge';
import { Button } from '@/yads/components/Button';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import {
  MAX_NAME_LENGTH,
  savedFilterStore,
  type SaveResult,
  type SavedFilterContent,
  type SavedFilterStore,
} from '@/utils/stores/saved-filter-store';

const REASON_TEXT: Record<Exclude<SaveResult, { ok: true }>['reason'], string> = {
  'empty-name': 'Enter a name.',
  'name-taken': 'You already have a saved filter with this name.',
  'too-many': 'You have the most saved filters allowed; delete one first.',
  'not-found': 'That saved filter is gone; it may have been deleted in another tab.',
};

export interface SavedFilterMenuProps {
  /** The signed-in user; sets are kept per user. */
  userId: string | null | undefined;
  /** The filters on now, saved by "Save" and "Update". */
  current: SavedFilterContent;
  /** Replaces the filters on now with a set's. */
  onApply: (content: SavedFilterContent, name: string) => void;
  store?: SavedFilterStore;
}

export default function SavedFilterMenu({ userId, current, onApply, store = savedFilterStore() }: SavedFilterMenuProps) {
  useSyncExternalStore(store.subscribe, store.getVersion, store.getVersion);
  const sets = store.list(userId);
  const defaultId = store.defaultId(userId);
  const [name, setName] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [renaming, setRenaming] = useState<{ id: string; name: string; error?: string } | null>(null);
  const [deleting, setDeleting] = useState<string | null>(null);

  if (!userId) {
    return <p className="text-sm text-muted-foreground">Sign in to save filters.</p>;
  }

  const save = (event: FormEvent) => {
    event.preventDefault();
    const result = store.save(userId, name, current);
    if (!result.ok) {
      setError(REASON_TEXT[result.reason]);
      return;
    }
    setError(null);
    setName('');
    setNotice(`Saved "${result.set.name}".`);
  };

  const rename = (event: FormEvent) => {
    event.preventDefault();
    if (!renaming) return;
    const result = store.rename(userId, renaming.id, renaming.name);
    if (!result.ok) {
      setRenaming({ ...renaming, error: REASON_TEXT[result.reason] });
      return;
    }
    setRenaming(null);
    setNotice(`Renamed to "${result.set.name}".`);
  };

  return (
    <section aria-label="Saved filters" className="space-y-4">
      {sets.length === 0 ? (
        <p className="text-sm text-muted-foreground">No saved filters yet. Save the filters that are on to use them again later.</p>
      ) : (
        <ul className="space-y-2" aria-label="Your saved filters">
          {sets.map((set) => {
            const count = set.customConditions.length + set.hiddenServices.length;
            const isDefault = set.id === defaultId;
            return (
              <li key={set.id} className="flex flex-wrap items-center gap-2 rounded-lg border border-border p-3">
                {renaming?.id === set.id ? (
                  <form onSubmit={rename} className="flex flex-1 flex-wrap items-end gap-2" aria-label={`Rename ${set.name}`}>
                    <Field label="New name" error={renaming.error}>
                      <Input
                        autoFocus
                        maxLength={MAX_NAME_LENGTH}
                        value={renaming.name}
                        onChange={(event: { target: { value: string } }) => setRenaming({ id: set.id, name: event.target.value })}
                        onKeyDown={(event: { key: string }) => {
                          if (event.key === 'Escape') setRenaming(null);
                        }}
                      />
                    </Field>
                    <Button type="submit" size="small">
                      Save name
                    </Button>
                    <Button type="button" appearance="secondary" size="small" onClick={() => setRenaming(null)}>
                      Cancel
                    </Button>
                  </form>
                ) : (
                  <>
                    <span className="font-medium text-foreground">{set.name}</span>
                    <span className="text-xs text-muted-foreground">{`${count} filter${count === 1 ? '' : 's'}`}</span>
                    {isDefault && <Badge color="blue">Default</Badge>}
                    <div className="ml-auto flex flex-wrap gap-1">
                      <Button
                        size="small"
                        aria-label={`Apply ${set.name}`}
                        onClick={() => {
                          onApply({ customConditions: set.customConditions, hiddenServices: set.hiddenServices }, set.name);
                          setNotice(`Applied "${set.name}".`);
                        }}
                      >
                        Apply
                      </Button>
                      <Button
                        size="small"
                        appearance="secondary"
                        aria-label={`Update ${set.name} with the filters on now`}
                        onClick={() => {
                          const result = store.update(userId, set.id, current);
                          setNotice(result.ok ? `Updated "${set.name}".` : REASON_TEXT[result.reason]);
                        }}
                      >
                        Update
                      </Button>
                      <Button
                        size="small"
                        appearance="secondary"
                        aria-label={`Rename ${set.name}`}
                        onClick={() => setRenaming({ id: set.id, name: set.name })}
                      >
                        Rename
                      </Button>
                      <Button
                        size="small"
                        appearance="secondary"
                        aria-label={isDefault ? `Stop using ${set.name} as default` : `Make ${set.name} the default`}
                        onClick={() => store.setDefault(userId, isDefault ? null : set.id)}
                      >
                        {isDefault ? 'Not default' : 'Make default'}
                      </Button>
                      {deleting === set.id ? (
                        <>
                          <Button
                            size="small"
                            appearance="destructive"
                            aria-label={`Delete ${set.name} for good`}
                            onClick={() => {
                              store.remove(userId, set.id);
                              setDeleting(null);
                              setNotice(`Deleted "${set.name}".`);
                            }}
                          >
                            Delete for good
                          </Button>
                          <Button size="small" appearance="ghost" onClick={() => setDeleting(null)}>
                            Keep
                          </Button>
                        </>
                      ) : (
                        <Button size="small" appearance="ghost" aria-label={`Delete ${set.name}`} onClick={() => setDeleting(set.id)}>
                          Delete
                        </Button>
                      )}
                    </div>
                  </>
                )}
              </li>
            );
          })}
        </ul>
      )}
      <form onSubmit={save} className="flex flex-wrap items-end gap-2" aria-label="Save the filters on now">
        <Field label="Save the filters on now as" error={error ?? undefined}>
          <Input
            maxLength={MAX_NAME_LENGTH}
            value={name}
            placeholder="Client errors"
            onChange={(event: { target: { value: string } }) => {
              setName(event.target.value);
              setError(null);
            }}
          />
        </Field>
        <Button type="submit" size="small">
          Save
        </Button>
      </form>
      <p role="status" aria-live="polite" className="text-sm text-muted-foreground">
        {notice ?? ''}
      </p>
    </section>
  );
}
