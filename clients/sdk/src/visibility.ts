import fs from 'node:fs';
import path from 'node:path';
import { atomicWrite } from './files.ts';
import {
  DEFAULT_EXPLORER_SORT_ORDER,
  DEFAULT_HIDDEN_ENTRIES,
  type ExplorerSortOrder,
  type HiddenEntry,
  type HiddenEntryKind,
  isDotEntry,
} from './obsidian-css.ts';

export {
  buildObsidianExplorerCss,
  buildObsidianHiddenCss,
  buildObsidianIconCss,
  buildObsidianSortCss,
  DEFAULT_EXPLORER_SORT_ORDER,
  DEFAULT_HIDDEN_ENTRIES,
  type ExplorerSortOrder,
  type HiddenEntry,
  type HiddenEntryKind,
  isDotEntry,
} from './obsidian-css.ts';

function normalizePattern(raw: string): { path: string; recursive: boolean } | undefined {
  let pattern = raw.trim().replace(/\\/g, '/');
  if (!pattern) return undefined;
  let recursive = false;
  if (pattern.startsWith('**/')) {
    recursive = true;
    pattern = pattern.slice(3);
  }
  pattern = pattern.replace(/^\/+|\/+$/g, '');
  if (!pattern || /[*?[\]{}]/.test(pattern)) return undefined;
  return { path: pattern, recursive };
}

function entryKey(entry: { path: string; recursive: boolean }): string {
  return `${entry.recursive ? '**/' : ''}${entry.path}`;
}

function inferKind(workspaceRoot: string | undefined, relPath: string, recursive: boolean): HiddenEntryKind {
  if (!workspaceRoot || recursive) return 'any';
  try {
    const stat = fs.statSync(path.join(workspaceRoot, relPath));
    if (stat.isDirectory()) return 'dir';
    if (stat.isFile()) return 'file';
  } catch {
    // Path may not exist yet; match both file and folder in Obsidian selectors.
  }
  return 'any';
}

function readJsonObject(file: string): Record<string, unknown> | undefined {
  if (!fs.existsSync(file)) return undefined;
  try {
    const parsed = JSON.parse(fs.readFileSync(file, 'utf8'));
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
  } catch {
    // Ignore malformed JSON so we never clobber user settings.
  }
  return undefined;
}

/**
 * Resolve the effective hidden entries for a workspace by combining
 * `DEFAULT_HIDDEN_ENTRIES` with any overrides in `.vscode/settings.json`'s `files.exclude`.
 */
export function resolveWorkspaceHiddenEntries(workspaceRoot?: string): HiddenEntry[] {
  const byKey = new Map<string, HiddenEntry>();
  const defaultByPath = new Map<string, HiddenEntry>();
  for (const entry of DEFAULT_HIDDEN_ENTRIES) {
    byKey.set(entryKey(entry), entry);
    defaultByPath.set(entry.path, entry);
  }

  if (!workspaceRoot) return Array.from(byKey.values());
  const settings = readJsonObject(path.join(workspaceRoot, '.vscode', 'settings.json'));
  const exclude = settings?.['files.exclude'];
  if (!exclude || typeof exclude !== 'object' || Array.isArray(exclude)) {
    return Array.from(byKey.values());
  }

  for (const [rawPattern, enabled] of Object.entries(exclude as Record<string, unknown>)) {
    if (typeof enabled !== 'boolean') continue;
    const parsed = normalizePattern(rawPattern);
    if (!parsed) continue;
    const key = entryKey(parsed);
    if (!enabled) {
      byKey.delete(key);
      const altKey = entryKey({ path: parsed.path, recursive: !parsed.recursive });
      byKey.delete(altKey);
      continue;
    }
    if (!byKey.has(key)) {
      const existingDefault = defaultByPath.get(parsed.path);
      byKey.set(key, {
        path: parsed.path,
        recursive: parsed.recursive,
        kind: existingDefault?.kind ?? inferKind(workspaceRoot, parsed.path, parsed.recursive),
      });
    }
  }

  return Array.from(byKey.values());
}

/**
 * Resolve the explorer sort order for a workspace by combining
 * `DEFAULT_EXPLORER_SORT_ORDER` (`filesFirst`) with `.vscode/settings.json`'s `explorer.sortOrder`.
 */
export function resolveWorkspaceSortOrder(workspaceRoot?: string): ExplorerSortOrder {
  if (!workspaceRoot) return DEFAULT_EXPLORER_SORT_ORDER;
  const settings = readJsonObject(path.join(workspaceRoot, '.vscode', 'settings.json'));
  const configured = settings?.['explorer.sortOrder'];
  if (typeof configured !== 'string') return DEFAULT_EXPLORER_SORT_ORDER;
  return configured === 'filesFirst' ? 'filesFirst' : 'default';
}

/** Convert hidden entries into a VS Code `files.exclude` map. */
export function buildVsCodeFilesExclude(entries: readonly HiddenEntry[]): Record<string, boolean> {
  const result: Record<string, boolean> = {};
  for (const entry of entries) {
    result[entryKey(entry)] = true;
  }
  return result;
}

function escapeRegex(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&');
}

function obsidianFilterForEntry(entry: HiddenEntry): string | undefined {
  if (isDotEntry(entry.path)) return undefined;
  if (!entry.recursive) {
    if (entry.kind === 'dir') return `${entry.path}/`;
    if (entry.kind === 'file') return entry.path;
    return `/^${escapeRegex(entry.path)}(?:\\/|$)/`;
  }
  const escaped = escapeRegex(entry.path);
  if (entry.kind === 'dir') return `/(?:^|\\/)${escaped}\\//`;
  if (entry.kind === 'file') return `/(?:^|\\/)${escaped}$/`;
  return `/(?:^|\\/)${escaped}(?:\\/|$)/`;
}

/**
 * Build Obsidian `userIgnoreFilters` values for non-dot hidden entries
 * (Obsidian hides dot-prefixed paths natively).
 */
export function buildObsidianIgnoreFilters(entries: readonly HiddenEntry[]): string[] {
  const filters: string[] = [];
  const seen = new Set<string>();
  for (const entry of entries) {
    const filter = obsidianFilterForEntry(entry);
    if (filter && !seen.has(filter)) {
      seen.add(filter);
      filters.push(filter);
    }
  }
  return filters;
}

/**
 * Merge Inbox hidden entries into `<vaultRoot>/.obsidian/app.json`'s `userIgnoreFilters`
 * without disturbing unrelated user filters. Returns true when `app.json` was updated.
 */
export function syncObsidianIgnoreFilters(vaultRoot: string, entries: readonly HiddenEntry[]): boolean {
  const obsidianDir = path.join(vaultRoot, '.obsidian');
  try {
    if (!fs.statSync(obsidianDir).isDirectory()) return false;
  } catch {
    return false;
  }

  const appJsonPath = path.join(obsidianDir, 'app.json');
  let appConfig: Record<string, unknown> = {};
  if (fs.existsSync(appJsonPath)) {
    const parsed = readJsonObject(appJsonPath);
    if (!parsed) return false;
    appConfig = { ...parsed };
  }

  const existing = Array.isArray(appConfig.userIgnoreFilters)
    ? appConfig.userIgnoreFilters.filter((item): item is string => typeof item === 'string')
    : [];
  const desired = buildObsidianIgnoreFilters(entries);
  const desiredSet = new Set(desired);
  const defaultFilters = new Set(buildObsidianIgnoreFilters(DEFAULT_HIDDEN_ENTRIES));

  const merged = existing.filter((item) => !defaultFilters.has(item) || desiredSet.has(item));
  for (const filter of desired) {
    if (!merged.includes(filter)) merged.push(filter);
  }

  const unchanged =
    merged.length === existing.length && merged.every((value, index) => value === existing[index]);
  if (unchanged) return false;

  appConfig.userIgnoreFilters = merged;
  atomicWrite(appJsonPath, `${JSON.stringify(appConfig, null, 2)}\n`, true);
  return true;
}

/**
 * Ensure `<workspaceRoot>/.vscode/settings.json` contains missing default `files.exclude` entries
 * without overwriting explicit user overrides (such as `false`). Returns true when updated.
 */
export function syncVsCodeFilesExclude(
  workspaceRoot: string,
  entries: readonly HiddenEntry[] = DEFAULT_HIDDEN_ENTRIES,
): boolean {
  const settingsPath = path.join(workspaceRoot, '.vscode', 'settings.json');
  if (!fs.existsSync(settingsPath)) return false;

  const settings = readJsonObject(settingsPath);
  if (!settings) return false;

  const currentExclude =
    settings['files.exclude'] &&
    typeof settings['files.exclude'] === 'object' &&
    !Array.isArray(settings['files.exclude'])
      ? { ...(settings['files.exclude'] as Record<string, unknown>) }
      : {};

  const desired = buildVsCodeFilesExclude(entries);
  let changed = false;
  for (const [key, value] of Object.entries(desired)) {
    if (currentExclude[key] === undefined) {
      currentExclude[key] = value;
      changed = true;
    }
  }
  if (!changed) return false;

  const next = { ...settings, 'files.exclude': currentExclude };
  atomicWrite(settingsPath, `${JSON.stringify(next, null, 2)}\n`, true);
  return true;
}
