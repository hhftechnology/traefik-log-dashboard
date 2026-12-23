// Reading an agent file for import, and turning the user's per-conflict
// choices into one importAgents request. Nothing here talks to the server:
// the store sends a dry run first, the dialog shows the conflicts from it,
// and only the user's confirm sends the real import.
//
// Accepted files: a v4 export ({format: "v4", agents}) and the v3 list the
// browser kept ({version, agents} from v3's export, or the bare array).
// Only name, url, token, enabled and description are sent; anything else in
// an entry (v3's id, number, location, tags) is dropped, because the server
// refuses unknown fields.
import type { Agent, ApiAgentCreate, ApiAgentImportRequest, ApiAgentImportResult } from './types/agent';

export type ImportFormat = ApiAgentImportRequest['format'];

export interface ParsedImport {
  format: ImportFormat;
  agents: ApiAgentCreate[];
}

export class ImportFileError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'ImportFileError';
  }
}

export const MAX_IMPORT_AGENTS = 500;

function asText(value: unknown): string | undefined {
  return typeof value === 'string' ? value : undefined;
}

function toEntry(raw: unknown, index: number): ApiAgentCreate {
  if (!raw || typeof raw !== 'object') throw new ImportFileError(`Entry ${index + 1} is not an agent.`);
  const item = raw as Record<string, unknown>;
  const name = asText(item.name)?.trim() ?? '';
  const url = asText(item.url)?.trim() ?? '';
  if (!name || !url) throw new ImportFileError(`Entry ${index + 1} needs a name and a URL.`);
  const entry: ApiAgentCreate = {
    name,
    url,
    enabled: typeof item.enabled === 'boolean' ? item.enabled : true,
    description: asText(item.description) ?? null,
  };
  const token = asText(item.token);
  if (token) entry.token = token;
  return entry;
}

export function parseImportFile(text: string): ParsedImport {
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    throw new ImportFileError('The file is not valid JSON.');
  }
  let format: ImportFormat;
  let list: unknown;
  if (Array.isArray(data)) {
    format = 'v3-browser';
    list = data;
  } else if (data && typeof data === 'object' && Array.isArray((data as { agents?: unknown }).agents)) {
    const doc = data as { format?: unknown; agents: unknown[] };
    format = doc.format === 'v4' ? 'v4' : 'v3-browser';
    list = doc.agents;
  } else {
    throw new ImportFileError('The file has no list of agents. Use a file exported from this page.');
  }
  const entries = list as unknown[];
  if (entries.length === 0) throw new ImportFileError('The file lists no agents.');
  if (entries.length > MAX_IMPORT_AGENTS) {
    throw new ImportFileError(`The file lists ${entries.length} agents; at most ${MAX_IMPORT_AGENTS} can be imported at once.`);
  }
  return { format, agents: entries.map(toEntry) };
}

export interface ImportConflict {
  index: number;
  name: string;
  url: string;
  /** The registered agent with this URL; absent when the file repeats itself. */
  agentId?: string;
  existingName?: string;
  /** The registered agent is defined by environment variables: never replaced. */
  envManaged: boolean;
  /** Replace is possible: a registered, non-environment agent. */
  replaceable: boolean;
}

export interface ImportProblem {
  index: number;
  name: string;
  message: string;
}

export interface ImportPreview {
  parsed: ParsedImport;
  /** Entries the import would add as they are. */
  newCount: number;
  conflicts: ImportConflict[];
  /** Entries the server would refuse for another reason. */
  problems: ImportProblem[];
}

export function buildPreview(parsed: ParsedImport, dryRun: ApiAgentImportResult, agents: Agent[]): ImportPreview {
  const conflicts: ImportConflict[] = [];
  const problems: ImportProblem[] = [];
  for (const skipped of dryRun.skipped) {
    const entry = parsed.agents[skipped.index];
    if (!entry) continue;
    if (skipped.error === 'agent_url_exists' || skipped.error === 'agent_env_managed') {
      const existing = skipped.agentId ? agents.find((a) => a.id === skipped.agentId) : undefined;
      const envManaged = skipped.error === 'agent_env_managed' || existing?.source === 'env';
      conflicts.push({
        index: skipped.index,
        name: entry.name,
        url: entry.url,
        agentId: skipped.agentId,
        existingName: existing?.name,
        envManaged,
        replaceable: Boolean(skipped.agentId) && !envManaged,
      });
    } else {
      problems.push({ index: skipped.index, name: entry.name, message: skipped.message });
    }
  }
  return { parsed, newCount: dryRun.created, conflicts, problems };
}

export type ConflictChoice = 'skip' | 'replace';

/**
 * The request for the user's choices: conflicts they skip, and entries the
 * server would refuse anyway, are left out; if any conflict is to replace,
 * the request asks for replace (the only conflicts left in it are those).
 */
export function buildImportRequest(
  preview: ImportPreview,
  choices: Record<number, ConflictChoice>,
): Pick<ApiAgentImportRequest, 'format' | 'agents' | 'onConflict'> {
  const drop = new Set<number>(preview.problems.map((p) => p.index));
  let replace = false;
  for (const conflict of preview.conflicts) {
    if (conflict.replaceable && choices[conflict.index] === 'replace') replace = true;
    else drop.add(conflict.index);
  }
  return {
    format: preview.parsed.format,
    agents: preview.parsed.agents.filter((_, index) => !drop.has(index)),
    onConflict: replace ? 'replace' : 'skip',
  };
}

/** The export as a downloadable file name: tld-agents-YYYY-MM-DD.json. */
export function exportFileName(exportedAt: string): string {
  const day = /^\d{4}-\d{2}-\d{2}/.exec(exportedAt)?.[0] ?? 'export';
  return `tld-agents-${day}.json`;
}
