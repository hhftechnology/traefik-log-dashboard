import { useState, type FormEvent } from 'react';
import { KeyRound, Plus } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Checkbox } from '@/yads/components/Checkbox';
import { Dialog } from '@/yads/components/Dialog';
import { Field } from '@/yads/components/Field';
import { Input } from '@/yads/components/Input';
import { Table, type TableColumn } from '@/yads/components/Table';
import { api, errorText, type ApiToken, type ApiTokenCreated, type Schemas } from '@/api/client';
import { useApiResource } from '@/hooks/useApiResource';
import { GROUP_ERROR, useFormCheck } from '@/hooks/useFormCheck';
import { toast } from '@/utils/toast';
import { nameProblem, wholeNumberProblem } from '@/utils/validate';
import { AccountSection } from './AccountSection';
import { formatWhen } from './format';
import { ConfirmDialog } from './ConfirmDialog';
import { CopyButton } from './CopyButton';

// Permissions a token can never carry: account changes need a session.
const SESSION_ONLY = new Set(['account:write']);

function CreateTokenDialog({ permissions, onCreated }: { permissions: string[]; onCreated: () => void }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState('');
  const [scopes, setScopes] = useState<string[]>([]);
  const [days, setDays] = useState('90');
  const [created, setCreated] = useState<ApiTokenCreated | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const check = useFormCheck({
    name: nameProblem(name),
    scopes: scopes.length === 0 ? 'Choose at least one permission.' : null,
    days: wholeNumberProblem(days, 1, 365, 'days'),
  });
  const choosable = permissions.filter((p) => !SESSION_ONLY.has(p)).sort();

  const close = (next: boolean) => {
    setOpen(next);
    if (!next) {
      // The secret is gone for good once the dialog closes.
      setCreated(null);
      setName('');
      setScopes([]);
      setDays('90');
      setError(null);
      check.reset();
    }
  };

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!check.passes(event.currentTarget)) return;
    setBusy(true);
    setError(null);
    try {
      const token = await api<ApiTokenCreated>('POST', '/me/tokens', {
        name: name.trim(),
        scopes,
        expiresInDays: Number(days),
      });
      setCreated(token);
      onCreated();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <Dialog.Trigger render={<Button appearance="primary" startIcon={Plus}>Create token</Button>} />
      <Dialog.Popup width={520}>
        <Dialog.Title>{created ? 'Copy your new token' : 'Create an API token'}</Dialog.Title>
        <Dialog.Body>
          {created ? (
            <div className="flex flex-col gap-4">
              <Banner type="warning" title="This is the only time the token is shown.">
                Copy it now and keep it somewhere safe. After you close this window it can’t be shown again.
              </Banner>
              <div className="flex items-center gap-2">
                <code data-testid="new-token" className="min-w-0 flex-1 break-all rounded-button bg-surface-canvas-overlay p-2 font-mono text-sm">
                  {created.token}
                </code>
                <CopyButton value={created.token} />
              </div>
              <div className="flex justify-end">
                <Dialog.Close render={<Button appearance="primary">Done</Button>} />
              </div>
            </div>
          ) : (
            <form className="flex flex-col gap-4" onSubmit={submit} noValidate>
              {error && <Banner type="danger" title={error} />}
              <Field label="Name" description="What the token is for, such as a script or the CLI." error={check.error('name')}>
                <Input name="tokenName" maxLength={128} {...check.field('name', name, setName)} />
              </Field>
              <Checkbox.Group
                aria-label="Permissions"
                aria-describedby={check.error('scopes') ? 'token-scopes-error' : undefined}
                value={scopes}
                onValueChange={(value: string[]) => setScopes(value)}
              >
                <span className="text-base font-semibold text-content-emphasized">Permissions</span>
                {choosable.map((permission) => (
                  <Checkbox key={permission} name="scopes" value={permission} label={permission} />
                ))}
                {check.error('scopes') && (
                  <p id="token-scopes-error" {...GROUP_ERROR} className="text-sm text-content-danger italic outline-none">
                    {check.error('scopes')}
                  </p>
                )}
              </Checkbox.Group>
              <Field
                label="Expires after (days)"
                description="1 to 365 days."
                error={check.error('days')}
              >
                <Input name="expiresInDays" inputMode="numeric" {...check.field('days', days, setDays, /[^0-9\s]/)} />
              </Field>
              <div className="flex justify-end gap-2">
                <Dialog.Close render={<Button appearance="secondary">Cancel</Button>} />
                <Button appearance="primary" type="submit" disabled={busy}>
                  Create token
                </Button>
              </div>
            </form>
          )}
        </Dialog.Body>
      </Dialog.Popup>
    </Dialog>
  );
}

export function TokensSection({ permissions, canWrite }: { permissions: string[]; canWrite: boolean }) {
  const tokens = useApiResource((signal) =>
    api<Schemas['ApiTokenList']>('GET', '/me/tokens', undefined, { signal }).then((list) => list.items),
  );

  const revoke = async (token: ApiToken) => {
    try {
      await api('DELETE', `/me/tokens/${encodeURIComponent(token.id)}`);
      toast.success('Token revoked', { description: token.name });
    } catch (err) {
      toast.error('Couldn’t revoke the token', { description: errorText(err) });
    }
    await tokens.reload();
  };

  const columns: TableColumn<ApiToken>[] = [
    {
      key: 'name',
      header: 'Name',
      renderCell: (t) => (
        <span className="flex items-center gap-2">
          <Icon icon={KeyRound} />
          {t.name}
        </span>
      ),
    },
    { key: 'scopes', header: 'Permissions', renderCell: (t) => t.scopes.join(', ') },
    { key: 'lastUsedAt', header: 'Last used', renderCell: (t) => formatWhen(t.lastUsedAt) },
    { key: 'expiresAt', header: 'Expires', renderCell: (t) => formatWhen(t.expiresAt) },
    {
      key: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      renderCell: (t) =>
        canWrite ? (
          <ConfirmDialog
            trigger={<Button appearance="ghost" size="small">Revoke</Button>}
            title={`Revoke “${t.name}”?`}
            description="Anything using this token stops working at once. This can’t be undone."
            confirmLabel="Revoke token"
            onConfirm={() => revoke(t)}
          />
        ) : null,
    },
  ];

  return (
    <AccountSection
      id="tokens"
      title="API tokens"
      description="For scripts, the CLI and other tools. A token can only do what you can, and only what you allow it."
      action={canWrite ? <CreateTokenDialog permissions={permissions} onCreated={() => void tokens.reload()} /> : null}
    >
      {tokens.error ? (
        <Banner type="danger" title="Couldn’t load your tokens" action={<Button size="small" onClick={tokens.reload}>Try again</Button>}>
          {errorText(tokens.error)}
        </Banner>
      ) : (
        <Table
          label="Your API tokens"
          columns={columns}
          data={tokens.data ?? []}
          idKey="id"
          emptyState={tokens.loading ? 'Loading…' : 'No tokens yet.'}
        />
      )}
    </AccountSection>
  );
}
