// Export the registered agents to a file, and import agents from one.
//
// Export: the server's exportAgents file, with names, URLs, enabled and
// descriptions only. Tokens are never in it.
// Import: the file is checked with a dry run first. The screen lists what
// would be added, each conflict (same URL as a registered agent, or an agent
// managed by environment variables, which is never replaced) with its own
// choice, and entries the server would refuse. Nothing changes until the
// user confirms.
import { useId, useState, type ChangeEvent } from 'react';
import { Download, Upload } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Banner } from '@/yads/components/Banner';
import { Button } from '@/yads/components/Button';
import { Card } from '@/yads/components/Card';
import { Checkbox } from '@/yads/components/Checkbox';
import { errorText } from '@/api/client';
import {
  buildImportRequest,
  buildPreview,
  exportFileName,
  ImportFileError,
  parseImportFile,
  type ConflictChoice,
  type ImportPreview,
  type ParsedImport,
} from '@/utils/agent-import';
import type { AgentLoadState } from '@/utils/stores/agent-store';
import type { Agent, ApiAgentExport, ApiAgentImportRequest, ApiAgentImportResult } from '@/utils/types/agent';

export interface AgentImportExportProps {
  agents: Agent[];
  state: AgentLoadState;
  canWrite: boolean;
  envOnly: boolean;
  onExport: () => Promise<ApiAgentExport>;
  onPreview: (parsed: ParsedImport) => Promise<ApiAgentImportResult>;
  onApply: (request: Pick<ApiAgentImportRequest, 'format' | 'agents' | 'onConflict'>) => Promise<ApiAgentImportResult>;
}

function plural(count: number, word = 'agent'): string {
  return `${count} ${count === 1 ? word : `${word}s`}`;
}

function download(doc: ApiAgentExport) {
  const blob = new Blob([`${JSON.stringify(doc, null, 2)}\n`], { type: 'application/json' });
  const href = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = href;
  link.download = exportFileName(doc.exportedAt);
  document.body.appendChild(link);
  link.click();
  link.remove();
  // Revoked a moment later: the browser may still be reading the file.
  window.setTimeout(() => URL.revokeObjectURL(href), 1000);
}

export default function AgentImportExport({ agents, state, canWrite, envOnly, onExport, onPreview, onApply }: AgentImportExportProps) {
  const inputId = useId();
  const [busy, setBusy] = useState(false);
  const [preview, setPreview] = useState<ImportPreview | null>(null);
  const [choices, setChoices] = useState<Record<number, ConflictChoice>>({});
  const [message, setMessage] = useState<{ type: 'success' | 'danger'; title: string; body?: string } | null>(null);
  const [inputKey, setInputKey] = useState(0);

  if (state === 'denied') {
    return <Banner type="warning" title="You don’t have permission to see agents." />;
  }
  if (!canWrite) {
    return <Banner type="info" title="Only users who can change agents can import or export them." />;
  }

  const exportNow = async () => {
    setBusy(true);
    setMessage(null);
    try {
      download(await onExport());
    } catch (error) {
      setMessage({ type: 'danger', title: 'Couldn’t export the agents', body: errorText(error) });
    } finally {
      setBusy(false);
    }
  };

  const reset = () => {
    setPreview(null);
    setChoices({});
    setInputKey((k) => k + 1);
  };

  const choose = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    if (!file) return;
    setBusy(true);
    setMessage(null);
    setPreview(null);
    try {
      const parsed = parseImportFile(await file.text());
      const dryRun = await onPreview(parsed);
      setPreview(buildPreview(parsed, dryRun, agents));
      setChoices({});
    } catch (error) {
      setMessage({
        type: 'danger',
        title: 'Couldn’t read the file',
        body: error instanceof ImportFileError ? error.message : errorText(error),
      });
      setInputKey((k) => k + 1);
    } finally {
      setBusy(false);
    }
  };

  const apply = async () => {
    if (!preview) return;
    setBusy(true);
    try {
      const result = await onApply(buildImportRequest(preview, choices));
      const left = preview.conflicts.filter((c) => !c.replaceable || choices[c.index] !== 'replace').length;
      const skipped = result.skipped.length + preview.problems.length + left;
      setMessage({
        type: 'success',
        title: `Import finished: ${plural(result.created)} added, ${result.updated ?? 0} replaced, ${skipped} skipped.`,
      });
      reset();
    } catch (error) {
      setMessage({ type: 'danger', title: 'The import was not made', body: errorText(error) });
    } finally {
      setBusy(false);
    }
  };

  const replacing = preview ? preview.conflicts.filter((c) => c.replaceable && choices[c.index] === 'replace').length : 0;

  return (
    <div className="flex flex-col gap-4">
      {message && (
        <Banner type={message.type} title={message.title} onDismiss={() => setMessage(null)} dismissLabel="Dismiss message">
          {message.body}
        </Banner>
      )}

      <Card padding={4}>
        <div className="flex flex-col gap-3">
          <h3 className="text-base font-semibold text-content-emphasized">Export</h3>
          <p className="text-sm text-content-subtle">
            Saves the agents added here as a JSON file with their names, URLs and descriptions. Tokens are never exported,
            and agents from environment variables are left out.
          </p>
          <div>
            <Button appearance="secondary" startIcon={Download} onClick={exportNow} disabled={busy}>
              Export agents
            </Button>
          </div>
        </div>
      </Card>

      <Card padding={4}>
        <div className="flex flex-col gap-3">
          <h3 className="text-base font-semibold text-content-emphasized">Import</h3>
          {envOnly ? (
            <Banner type="info" title="Agents are managed by environment variables, so import is off." />
          ) : (
            <>
              <p className="text-sm text-content-subtle">
                Takes a file exported from this page or the agent list from v3. You see what would change before anything does.
              </p>
              <label htmlFor={inputId} className="flex w-fit items-center gap-2 text-sm font-semibold text-content-emphasized">
                <Icon icon={Upload} /> Choose a file to import
              </label>
              <input
                key={inputKey}
                id={inputId}
                type="file"
                accept="application/json,.json"
                disabled={busy}
                onChange={choose}
                className="text-sm text-content-primary"
              />
            </>
          )}

          {preview && (
            <section aria-label="Import preview" className="flex flex-col gap-3 border-t border-border-default pt-3">
              <p>
                {preview.newCount === 0 ? 'No new agents would be added.' : `${plural(preview.newCount)} would be added.`} Nothing
                changes until you confirm.
              </p>
              {preview.conflicts.length > 0 && (
                <div className="flex flex-col gap-2">
                  <h4 className="font-semibold text-content-emphasized">
                    {plural(preview.conflicts.length, 'conflict')}: choose what to do with each
                  </h4>
                  <ul className="flex flex-col gap-2">
                    {preview.conflicts.map((c) => (
                      <li key={c.index} className="rounded-button border border-border-default p-3">
                        <p className="font-semibold text-content-emphasized">{c.name}</p>
                        <p className="text-sm text-content-subtle">{c.url}</p>
                        {c.envManaged ? (
                          <p className="mt-1 text-sm">
                            Same URL as {c.existingName ? `“${c.existingName}”` : 'an agent'}, which is managed by environment and
                            can’t be replaced. This entry is skipped.
                          </p>
                        ) : c.replaceable ? (
                          <div className="mt-2">
                            <Checkbox
                              name={`replace-${c.index}`}
                              label={`Replace “${c.existingName ?? 'the registered agent'}” with this entry`}
                              description="Left unticked, this entry is skipped and the registered agent stays as it is."
                              checked={choices[c.index] === 'replace'}
                              onCheckedChange={(on: boolean) =>
                                setChoices((current) => ({ ...current, [c.index]: on ? 'replace' : 'skip' }))
                              }
                            />
                          </div>
                        ) : (
                          <p className="mt-1 text-sm">The file lists this URL more than once. This entry is skipped.</p>
                        )}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {preview.problems.length > 0 && (
                <div className="flex flex-col gap-1">
                  <h4 className="font-semibold text-content-emphasized">Skipped: the server would refuse these</h4>
                  <ul className="list-inside list-disc text-sm">
                    {preview.problems.map((p) => (
                      <li key={p.index}>
                        {p.name}: {p.message}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              <div className="flex flex-wrap justify-end gap-2">
                <Button appearance="secondary" onClick={reset} disabled={busy}>
                  Cancel
                </Button>
                <Button appearance="primary" onClick={apply} disabled={busy || (preview.newCount === 0 && replacing === 0)}>
                  {replacing > 0 ? `Import and replace ${plural(replacing)}` : 'Import'}
                </Button>
              </div>
            </section>
          )}
        </div>
      </Card>
    </div>
  );
}
