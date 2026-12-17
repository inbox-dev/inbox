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
    '.nav-folder.mod-root > .nav-folder-children:has(> .nav-file),',
    '.nav-folder:not(.is-collapsed) > .nav-folder-children:has(> .nav-file) {',
    '  display: flex;',
    '  flex-direction: column;',
    '}',
    '.nav-files-container > div:has(> .nav-file) > .nav-file,',
    '.nav-folder.mod-root > .nav-folder-children:has(> .nav-file) > .nav-file,',
    '.nav-folder:not(.is-collapsed) > .nav-folder-children:has(> .nav-file) > .nav-file {',
    '  order: -1;',
    '}',
    '.nav-files-container > div:has(> .nav-file) > .nav-folder,',
    '.nav-folder.mod-root > .nav-folder-children:has(> .nav-file) > .nav-folder,',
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
