import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, expect, test } from 'vitest';
import {
  buildObsidianExplorerCss,
  buildObsidianHiddenCss,
  buildObsidianIgnoreFilters,
  buildObsidianSortCss,
  buildVsCodeFilesExclude,
  DEFAULT_HIDDEN_ENTRIES,
  isLongPasteText,
  resolveWorkspaceHiddenEntries,
  resolveWorkspaceSortOrder,
  syncObsidianIgnoreFilters,
  syncVsCodeFilesExclude,
} from '../index.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});

function makeTempDir(prefix: string): string {
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), prefix)));
  cleanups.push(() => fs.rmSync(dir, { recursive: true, force: true }));
  return dir;
}

test('default hidden entries match VS Code files.exclude and Obsidian non-dot filters', () => {
  expect(buildVsCodeFilesExclude(DEFAULT_HIDDEN_ENTRIES)).toEqual({
    '**/.inbox': true,
    '**/.agents': true,
    '**/.obsidian': true,
    '**/.vscode': true,
    'AGENTS.md': true,
    attach: true,
  });

  expect(buildObsidianIgnoreFilters(DEFAULT_HIDDEN_ENTRIES)).toEqual(['AGENTS.md', 'attach/']);

  const css = buildObsidianHiddenCss(DEFAULT_HIDDEN_ENTRIES);
  expect(css).toContain('.nav-file:has(> .nav-file-title[data-path="AGENTS.md"])');
  expect(css).toContain('.nav-folder:has(> .nav-folder-title[data-path="attach"])');
  expect(css).not.toContain('.inbox');
  expect(css).not.toContain('.vscode');
});

test('resolveWorkspaceHiddenEntries merges .vscode/settings.json additions and explicit false overrides', () => {
  const root = makeTempDir('inbox-vis-');
  fs.mkdirSync(path.join(root, '.vscode'), { recursive: true });
  fs.mkdirSync(path.join(root, 'scratch-notes'), { recursive: true });
  fs.writeFileSync(
    path.join(root, '.vscode', 'settings.json'),
    JSON.stringify({
      'files.exclude': {
        'AGENTS.md': false,
        'scratch-notes': true,
        '**/node_modules': true,
        '**/*.pyc': true,
      },
    }),
  );

  const entries = resolveWorkspaceHiddenEntries(root);
  expect(entries.find((e) => e.path === 'AGENTS.md')).toBeUndefined();
  expect(entries.find((e) => e.path === 'attach')).toEqual({
    path: 'attach',
    kind: 'dir',
    recursive: false,
  });
  expect(entries.find((e) => e.path === 'scratch-notes')).toEqual({
    path: 'scratch-notes',
    kind: 'dir',
    recursive: false,
  });
  expect(entries.find((e) => e.path === 'node_modules')).toEqual({
    path: 'node_modules',
    kind: 'any',
    recursive: true,
  });

  const css = buildObsidianHiddenCss(entries);
  expect(css).not.toContain('AGENTS.md');
  expect(css).toContain('.nav-folder:has(> .nav-folder-title[data-path="scratch-notes"])');
  expect(css).toContain('.nav-folder:has(> .nav-folder-title[data-path$="/node_modules"])');
});

test('syncObsidianIgnoreFilters preserves user filters, updates idempotently, and drops disabled defaults', () => {
  const root = makeTempDir('inbox-obs-sync-');
  fs.mkdirSync(path.join(root, '.obsidian'), { recursive: true });
  const appJson = path.join(root, '.obsidian', 'app.json');
  fs.writeFileSync(appJson, JSON.stringify({ promptDelete: false, userIgnoreFilters: ['custom-dir/'] }));

  expect(syncObsidianIgnoreFilters(root, DEFAULT_HIDDEN_ENTRIES)).toBe(true);
  expect(JSON.parse(fs.readFileSync(appJson, 'utf8'))).toEqual({
    promptDelete: false,
    userIgnoreFilters: ['custom-dir/', 'AGENTS.md', 'attach/'],
  });

  // Second sync is a no-op.
  expect(syncObsidianIgnoreFilters(root, DEFAULT_HIDDEN_ENTRIES)).toBe(false);

  // Disabling AGENTS.md removes only that managed default while preserving user filter.
  const withoutAgents = DEFAULT_HIDDEN_ENTRIES.filter((e) => e.path !== 'AGENTS.md');
  expect(syncObsidianIgnoreFilters(root, withoutAgents)).toBe(true);
  expect(JSON.parse(fs.readFileSync(appJson, 'utf8')).userIgnoreFilters).toEqual(['custom-dir/', 'attach/']);
});

test('syncVsCodeFilesExclude fills missing defaults without overriding explicit false', () => {
  const root = makeTempDir('inbox-vsc-sync-');
  fs.mkdirSync(path.join(root, '.vscode'), { recursive: true });
  const settingsPath = path.join(root, '.vscode', 'settings.json');
  fs.writeFileSync(
    settingsPath,
    JSON.stringify({
      'files.exclude': {
        'AGENTS.md': false,
      },
    }),
  );

  expect(syncVsCodeFilesExclude(root, DEFAULT_HIDDEN_ENTRIES)).toBe(true);
  const updated = JSON.parse(fs.readFileSync(settingsPath, 'utf8'));
  expect(updated['files.exclude']['AGENTS.md']).toBe(false);
  expect(updated['files.exclude'].attach).toBe(true);
  expect(updated['files.exclude']['**/.inbox']).toBe(true);

  expect(syncVsCodeFilesExclude(root, DEFAULT_HIDDEN_ENTRIES)).toBe(false);
});

test('isLongPasteText counts Unicode code points consistently with VS Code threshold', () => {
  expect(isLongPasteText('a'.repeat(100))).toBe(false);
  expect(isLongPasteText('a'.repeat(101))).toBe(true);
  expect(isLongPasteText('中'.repeat(101))).toBe(true);
  expect(isLongPasteText('🎉'.repeat(100))).toBe(false);
  expect(isLongPasteText('🎉'.repeat(101))).toBe(true);
});

test('resolveWorkspaceSortOrder defaults to filesFirst and honors .vscode/settings.json override', () => {
  const root = makeTempDir('inbox-sort-');
  expect(resolveWorkspaceSortOrder(root)).toBe('filesFirst');
  expect(buildObsidianSortCss('filesFirst')).toContain('order: -1;');
  expect(buildObsidianSortCss('default')).toBe('');

  fs.mkdirSync(path.join(root, '.vscode'), { recursive: true });
  fs.writeFileSync(
    path.join(root, '.vscode', 'settings.json'),
    JSON.stringify({ 'explorer.sortOrder': 'default' }),
  );
  expect(resolveWorkspaceSortOrder(root)).toBe('default');

  const combined = buildObsidianExplorerCss(DEFAULT_HIDDEN_ENTRIES, 'filesFirst');
  expect(combined).toContain('data-path="AGENTS.md"');
  expect(combined).toContain('order: -1;');
  expect(combined).toContain('.nav-file-title[data-path="new.md"]');
  expect(combined).toContain('.nav-folder-title[data-path="doing"]');
});
