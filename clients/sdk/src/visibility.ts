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

function svgMask(body: string): string {
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="black" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${body}</svg>`;
  return `url("data:image/svg+xml,${encodeURIComponent(svg)}")`;
}

const ICONS = {
  folder: svgMask(
    '<path d="M4 20h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.93a2 2 0 0 1-1.66-.9l-.82-1.2A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13c0 1.1.9 2 2 2Z"/>',
  ),
  folderOpen: svgMask(
    '<path d="m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2"/>',
  ),
  fileText: svgMask(
    '<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="M10 9H8"/><path d="M16 13H8"/><path d="M16 17H8"/>',
  ),
  squarePen: svgMask(
    '<path d="M12 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/><path d="M18.375 2.625a1 1 0 0 1 3 3l-9.013 9.014a2 2 0 0 1-.853.505l-2.873.84a.5.5 0 0 1-.62-.62l.84-2.873a2 2 0 0 1 .506-.852z"/>',
  ),
  inbox: svgMask(
    '<polyline points="22 12 16 12 14 15 10 15 8 12 2 12"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/>',
  ),
  zap: svgMask(
    '<path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z"/>',
  ),
  checkCircle: svgMask('<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>'),
  clock: svgMask('<circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/>'),
  briefcase: svgMask(
    '<path d="M16 20V4a2 2 0 0 0-2-2h-4a2 2 0 0 0-2 2v16"/><rect width="20" height="14" x="2" y="6" rx="2"/>',
  ),
  settings: svgMask(
    '<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/>',
  ),
  lightbulb: svgMask(
    '<path d="M15 14c.2-1 .7-1.7 1.5-2.5 1-.9 1.5-2.2 1.5-3.5A6 6 0 0 0 6 8c0 1 .2 2.2 1.5 3.5.7.7 1.3 1.5 1.5 2.5"/><path d="M9 18h6"/><path d="M10 22h4"/>',
  ),
  bookOpen: svgMask(
    '<path d="M12 7v14"/><path d="M3 18a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h5a4 4 0 0 1 4 4 4 4 0 0 1 4-4h5a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1h-6a3 3 0 0 0-3 3 3 3 0 0 0-3-3z"/>',
  ),
  globe: svgMask(
    '<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/>',
  ),
  image: svgMask(
    '<rect width="18" height="18" x="3" y="3" rx="2" ry="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/>',
  ),
  fileCode: svgMask(
    '<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="m10 13-2 2 2 2"/><path d="m14 17 2-2-2-2"/>',
  ),
};

function iconRule(selectors: string[], mask: string, color: string): string {
  return `${selectors.join(',\n')} {\n  -webkit-mask-image: ${mask};\n  mask-image: ${mask};\n  background-color: ${color};\n}`;
}

/**
 * Build crisp Lucide-style semantic SVG icons for Obsidian's File Explorer
 * so Inbox buckets, entrypoints, and common files match VS Code's visual clarity.
 */
export function buildObsidianIconCss(): string {
  const base = [
    '.nav-file-title-content:not(.is-being-renamed),',
    '.nav-folder-title-content:not(.is-being-renamed) {',
    '  display: inline-flex;',
    '  align-items: center;',
    '}',
    '.nav-file-title-content:not(.is-being-renamed)::before,',
    '.nav-folder-title-content:not(.is-being-renamed)::before {',
    '  content: "";',
    '  display: inline-block;',
    '  flex-shrink: 0;',
    '  width: 15px;',
    '  height: 15px;',
    '  margin-right: 6px;',
    '  -webkit-mask-repeat: no-repeat;',
    '  mask-repeat: no-repeat;',
    '  -webkit-mask-position: center;',
    '  mask-position: center;',
    '  -webkit-mask-size: contain;',
    '  mask-size: contain;',
    '}',
  ].join('\n');

  const rules = [
    // Default folder & file icons (wrapped in :where() so semantic overrides always win even when expanded)
    iconRule(
      [':where(.nav-folder-title > .nav-folder-title-content:not(.is-being-renamed))::before'],
      ICONS.folder,
      'var(--color-blue, #54aeff)',
    ),
    iconRule(
      [
        ':where(.nav-folder:not(.is-collapsed) > .nav-folder-title > .nav-folder-title-content:not(.is-being-renamed))::before',
      ],
      ICONS.folderOpen,
      'var(--color-blue, #54aeff)',
    ),
    iconRule(
      [':where(.nav-file-title > .nav-file-title-content:not(.is-being-renamed))::before'],
      ICONS.fileText,
      'var(--text-muted, #6e7781)',
    ),

    // File type icons
    iconRule(
      ['.nav-file-title[data-path$=".html"] > .nav-file-title-content:not(.is-being-renamed)::before'],
      ICONS.globe,
      'var(--color-orange, #d97706)',
    ),
    iconRule(
      [
        '.nav-file-title[data-path$=".png"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path$=".jpg"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path$=".jpeg"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path$=".webp"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path$=".gif"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path$=".svg"] > .nav-file-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.image,
      'var(--color-pink, #db2777)',
    ),
    iconRule(
      [
        '.nav-file-title[data-path$=".json"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path$=".yaml"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path$=".yml"] > .nav-file-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.fileCode,
      'var(--color-yellow, #ca8a04)',
    ),

    // Inbox task bucket files inherit bucket semantics
    iconRule(
      [
        '.nav-file-title[data-path^="action/"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path^="0-action/"] > .nav-file-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.fileText,
      'var(--color-orange, #d97706)',
    ),
    iconRule(
      [
        '.nav-file-title[data-path^="doing/"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path^="1-doing/"] > .nav-file-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.fileText,
      'var(--color-blue, #3b82f6)',
    ),
    iconRule(
      [
        '.nav-file-title[data-path^="done/"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path^="2-done/"] > .nav-file-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.fileText,
      'var(--color-green, #16a34a)',
    ),
    iconRule(
      [
        '.nav-file-title[data-path^="later/"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path^="3-later/"] > .nav-file-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.fileText,
      'var(--color-purple, #8b5cf6)',
    ),

    // Inbox top-level entrypoints & semantic folders
    iconRule(
      [
        '.nav-file-title[data-path="new.md"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path="compose.md"] > .nav-file-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.squarePen,
      'var(--interactive-accent, #2f81f7)',
    ),
    iconRule(
      [
        '.nav-file-title[data-path$="/INDEX.md"] > .nav-file-title-content:not(.is-being-renamed)::before',
        '.nav-file-title[data-path="INDEX.md"] > .nav-file-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.bookOpen,
      'var(--color-cyan, #0891b2)',
    ),
    iconRule(
      [
        '.nav-folder-title[data-path="action"] > .nav-folder-title-content:not(.is-being-renamed)::before',
        '.nav-folder-title[data-path="0-action"] > .nav-folder-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.inbox,
      'var(--color-orange, #d97706)',
    ),
    iconRule(
      [
        '.nav-folder-title[data-path="doing"] > .nav-folder-title-content:not(.is-being-renamed)::before',
        '.nav-folder-title[data-path="1-doing"] > .nav-folder-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.zap,
      'var(--color-blue, #3b82f6)',
    ),
    iconRule(
      [
        '.nav-folder-title[data-path="done"] > .nav-folder-title-content:not(.is-being-renamed)::before',
        '.nav-folder-title[data-path="2-done"] > .nav-folder-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.checkCircle,
      'var(--color-green, #16a34a)',
    ),
    iconRule(
      [
        '.nav-folder-title[data-path="later"] > .nav-folder-title-content:not(.is-being-renamed)::before',
        '.nav-folder-title[data-path="3-later"] > .nav-folder-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.clock,
      'var(--color-purple, #8b5cf6)',
    ),
    iconRule(
      ['.nav-folder-title[data-path="projects"] > .nav-folder-title-content:not(.is-being-renamed)::before'],
      ICONS.briefcase,
      'var(--color-cyan, #0891b2)',
    ),
    iconRule(
      [
        '.nav-folder-title[data-path="projects/_ideas"] > .nav-folder-title-content:not(.is-being-renamed)::before',
      ],
      ICONS.lightbulb,
      'var(--color-yellow, #ca8a04)',
    ),
    iconRule(
      ['.nav-folder-title[data-path="settings"] > .nav-folder-title-content:not(.is-being-renamed)::before'],
      ICONS.settings,
      'var(--text-muted, #6e7781)',
    ),
  ];

  return `${base}\n${rules.join('\n')}\n`;
}

/** Build combined File Explorer CSS (hidden entries + sort order + semantic icons) for Obsidian. */
export function buildObsidianExplorerCss(
  entries: readonly HiddenEntry[],
  sortOrder: ExplorerSortOrder = DEFAULT_EXPLORER_SORT_ORDER,
): string {
  return [buildObsidianHiddenCss(entries), buildObsidianSortCss(sortOrder), buildObsidianIconCss()]
    .filter(Boolean)
    .join('\n');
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
