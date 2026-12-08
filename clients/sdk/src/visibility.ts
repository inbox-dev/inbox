import fs from 'node:fs';
import path from 'node:path';
import { atomicWrite } from './files.ts';

export type HiddenEntryKind = 'dir' | 'file' | 'any';
export type ExplorerSortOrder = 'filesFirst' | 'default';

export const DEFAULT_EXPLORER_SORT_ORDER: ExplorerSortOrder = 'filesFirst';

export interface HiddenEntry {
  /** Workspace-relative path using forward slashes, without leading or trailing slashes. */
  readonly path: string;
  /** Target kind used to render editor-specific selectors and ignore filters. */
  readonly kind: HiddenEntryKind;
  /** True when matching at any depth (e.g. VS Code "**\/.inbox"), false for workspace-root only. */
  readonly recursive: boolean;
}

/**
 * Canonical workspace paths hidden across Inbox editor clients (VS Code & Obsidian).
 * Keep aligned with `cmd/inbox/cmd_init.go`.
 */
export const DEFAULT_HIDDEN_ENTRIES: readonly HiddenEntry[] = [
  { path: '.inbox', kind: 'dir', recursive: true },
  { path: '.agents', kind: 'dir', recursive: true },
  { path: '.obsidian', kind: 'dir', recursive: true },
  { path: '.vscode', kind: 'dir', recursive: true },
  { path: 'AGENTS.md', kind: 'file', recursive: false },
  { path: 'attach', kind: 'dir', recursive: false },
];

export function isDotEntry(relPath: string): boolean {
  return relPath.split('/').some((part) => part.startsWith('.'));
}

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
      // Also allow disabling a recursive default via its non-recursive path (and vice versa).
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

function escapeCssAttr(value: string): string {
  return value.replace(/\\/g, '\\\\').replace(/"/g, '\\"');
}

/**
 * Build CSS rules that hide non-dot hidden entries from Obsidian's File Explorer
 * (Obsidian's native `userIgnoreFilters` only dims them instead of hiding them).
 */
export function buildObsidianHiddenCss(entries: readonly HiddenEntry[]): string {
  const selectors: string[] = [];
  for (const entry of entries) {
    if (isDotEntry(entry.path)) continue;
    const esc = escapeCssAttr(entry.path);
    if (entry.kind === 'file' || entry.kind === 'any') {
      selectors.push(`.nav-file:has(> .nav-file-title[data-path="${esc}"])`);
      if (entry.recursive) {
        selectors.push(`.nav-file:has(> .nav-file-title[data-path$="/${esc}"])`);
      }
    }
    if (entry.kind === 'dir' || entry.kind === 'any') {
      selectors.push(`.nav-folder:has(> .nav-folder-title[data-path="${esc}"])`);
      if (entry.recursive) {
        selectors.push(`.nav-folder:has(> .nav-folder-title[data-path$="/${esc}"])`);
      }
    }
  }
  if (selectors.length === 0) return '';
  return `${selectors.join(',\n')} {\n  display: none !important;\n}\n`;
}

/**
 * Build CSS rules that align Obsidian's File Explorer ordering with VS Code's `explorer.sortOrder`.
 * For `filesFirst`, files (e.g. `new.md`, `INDEX.md`) appear above folders while preserving native order within each group.
 */
export function buildObsidianSortCss(sortOrder: ExplorerSortOrder): string {
  if (sortOrder !== 'filesFirst') return '';
  return [
    '.nav-files-container > div:has(> .nav-file),',
    '.nav-folder:not(.is-collapsed) > .nav-folder-children:has(> .nav-file) {',
    '  display: flex;',
    '  flex-direction: column;',
    '}',
    '.nav-files-container > div:has(> .nav-file) > .nav-file,',
    '.nav-folder:not(.is-collapsed) > .nav-folder-children:has(> .nav-file) > .nav-file {',
    '  order: -1;',
    '}',
    '.nav-files-container > div:has(> .nav-file) > .nav-folder,',
    '.nav-folder:not(.is-collapsed) > .nav-folder-children:has(> .nav-file) > .nav-folder {',
    '  order: 0;',
    '}',
    '',
  ].join('\n');
}

/** Build combined File Explorer CSS (hidden entries + sort order) for Obsidian. */
export function buildObsidianExplorerCss(
  entries: readonly HiddenEntry[],
  sortOrder: ExplorerSortOrder = DEFAULT_EXPLORER_SORT_ORDER,
): string {
  return [buildObsidianHiddenCss(entries), buildObsidianSortCss(sortOrder)].filter(Boolean).join('\n');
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

  // Keep unrelated user filters; drop managed defaults that were explicitly disabled.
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
