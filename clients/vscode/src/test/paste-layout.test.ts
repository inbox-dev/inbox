import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { afterEach, expect, test } from 'vitest';
import { TaskStore } from '../../../sdk/src/index.ts';
import { type ClipboardSnapshot, fileResourcesToMarkdownLinks } from '../clipboard.ts';
import { activate } from '../extension.ts';
import { createSplitLayout } from '../layout.ts';
import { pasteContext } from '../paste.ts';
import { createMockVscode, createWorkspaceFixture, makeTextDocument } from './mock-vscode.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});
const registerCleanup = (fn: () => void) => cleanups.push(fn);

test('visual paste handles vscode.markdown.editor Cmd+V hook, Cmd+Option+V clipboard, and symlink-relative images', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn', threshold: 100 });

  const appliedEdits: any[] = [];
  const executedCommands: Array<{ cmd: string; args: unknown[] }> = [];
  const openDocs = new Map<string, any>();

  class TabInputText {
    uri: any;
    constructor(uri: any) {
      this.uri = uri;
    }
  }
  class TabInputCustom {
    uri: any;
    viewType: string;
    constructor(uri: any, viewType: string) {
      this.uri = uri;
      this.viewType = viewType;
    }
  }
  vscode.TabInputText = TabInputText;
  vscode.TabInputCustom = TabInputCustom;
  vscode.workspace.openTextDocument = async (uri) => {
    if (!openDocs.has(uri.fsPath)) {
      const doc = makeTextDocument(vscode, uri.fsPath, fs.readFileSync(uri.fsPath, 'utf8'));
      doc.version = 1;
      openDocs.set(uri.fsPath, doc);
    }
    return openDocs.get(uri.fsPath);
  };
  vscode.workspace.applyEdit = async (edit) => {
    appliedEdits.push(edit);
    return true;
  };
  vscode.commands.executeCommand = async (cmd: string, ...args: unknown[]) => {
    executedCommands.push({ cmd, args });
    return true;
  };
  const activeTabGroup: { activeTab: any } = { activeTab: undefined };
  (vscode.window as any).tabGroups = { activeTabGroup };

  let nextClipboard: ClipboardSnapshot = { kind: 'empty' };
  activate({ subscriptions: [] }, vscode, {
    home: fx.home,
    clipboard: {
      readClipboard: async (dest) => {
        if (nextClipboard.kind === 'image') fs.writeFileSync(dest, Buffer.from([137, 80, 78, 71]));
        return nextClipboard;
      },
    },
  });

  const sampleWithParens = path.join(fx.base, 'doc (1).md');
  const linked = fileResourcesToMarkdownLinks(pathToFileURL(sampleWithParens).href);
  const escapedLabel = sampleWithParens.replace(/([\\`*_[\]<>])/g, '\\$1');
  expect(linked).toBe(
    `[${escapedLabel}](vscode://file${encodeURI(sampleWithParens).replace(/\(/g, '%28').replace(/\)/g, '%29')})`,
  );

  activeTabGroup.activeTab = {
    input: new TabInputCustom(vscode.Uri.file(fx.newMd), 'vscode.markdown.editor'),
  };
  const tryPaste = state.commands.get('box.tryPasteAttachments')!;
  expect(tryPaste).toBeTruthy();

  nextClipboard = { kind: 'files', resources: pathToFileURL(fx.notesA).href };
  expect(await tryPaste({ file: fx.newMd, version: 1 })).toBe(true);
  expect(appliedEdits.at(-1).ops[0].text).toMatch(/vscode:\/\/file.*notes\.md/);

  nextClipboard = { kind: 'text', text: 'a'.repeat(101) };
  expect(await tryPaste({ file: fx.newMd, version: 1 })).toBe(true);
  expect(appliedEdits.at(-1).ops[0].text).toMatch(
    /\[pasted-text\.txt\]\(\.inbox\/queue\/\.attachments\/[0-9a-f-]+-pasted-text\.txt\)/,
  );

  nextClipboard = { kind: 'text', text: 'short text' };
  expect(await tryPaste({ file: fx.newMd, version: 1 })).toBe(false);

  const viewDir = path.join(fx.workspace, 'action');
  fs.mkdirSync(viewDir, { recursive: true });
  const viewLink = path.join(viewDir, 'Alpha Task.md');
  fs.symlinkSync(path.relative(viewDir, fx.receiptA), viewLink);
  activeTabGroup.activeTab = {
    input: new TabInputCustom(vscode.Uri.file(viewLink), 'vscode.markdown.editor'),
  };

  nextClipboard = { kind: 'image', format: 'png' };
  expect(await tryPaste({ file: viewLink, version: 1 })).toBe(true);
  expect(appliedEdits.at(-1).ops[0].text).toMatch(
    /!\[image\.png\]\(\.\.\/\.inbox\/tasks\/alpha\/attachments\/[0-9a-f-]+-image\.png\)/,
  );

  const doc = makeTextDocument(vscode, fx.receiptA, fs.readFileSync(fx.receiptA, 'utf8'));
  const selection = new vscode.Range(6, 0, 6, 0);
  activeTabGroup.activeTab = { input: new TabInputText(vscode.Uri.file(fx.receiptA)) };
  state.activeTextEditor = { document: doc, selection };

  nextClipboard = { kind: 'text', text: 'b'.repeat(120) };
  await state.commands.get('inbox.pasteVisual')!();
  expect(appliedEdits.at(-1).ops[0].type).toBe('replace');
  expect(appliedEdits.at(-1).ops[0].text).toMatch(
    /^\[pasted-text\.txt\]\(attachments\/[0-9a-f-]+-pasted-text\.txt\)$/,
  );

  nextClipboard = { kind: 'text', text: 'short' };
  await state.commands.get('inbox.pasteVisual')!();
  expect(executedCommands.at(-1)?.cmd).toBe('editor.action.clipboardPasteAction');
});

test('split layout keeps receipts in Column One and moves opened artifacts to Column Two', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  const store = new TaskStore([fx.workspace], fx.home);

  const commands: Array<{ cmd: string; args: unknown[] }> = [];
  vscode.commands.executeCommand = async (cmd: string, ...args: unknown[]) => {
    commands.push({ cmd, args });
    return true;
  };

  const tabChanges = new vscode.EventEmitter<any>();
  const groupChanges = new vscode.EventEmitter<void>();
  const group1: any = { viewColumn: vscode.ViewColumn.One, tabs: [], activeTab: undefined };
  const group2: any = { viewColumn: vscode.ViewColumn.Two, tabs: [], activeTab: undefined };
  const tabGroups: any = {
    all: [group1],
    activeTabGroup: group1,
    onDidChangeTabs: tabChanges.event,
    onDidChangeTabGroups: groupChanges.event,
  };
  (vscode.window as any).tabGroups = tabGroups;

  const receiptTab = { input: { uri: vscode.Uri.file(fx.receiptA) }, isPreview: true };
  group1.tabs = [receiptTab];
  group1.activeTab = receiptTab;

  const layout = createSplitLayout(vscode, store);
  await new Promise((resolve) => setImmediate(resolve));
  expect(commands.map((c) => c.cmd)).toEqual(['workbench.action.keepEditor']);
  receiptTab.isPreview = false;

  commands.length = 0;
  const artifactTab1 = { input: { uri: vscode.Uri.file(fx.notesA) }, isPreview: false };
  group1.tabs = [receiptTab, artifactTab1];
  group1.activeTab = artifactTab1;
  await layout.handleChange({ opened: [artifactTab1], closed: [], changed: [] });
  expect(commands.map((c) => c.cmd)).toEqual(['workbench.action.moveEditorToRightGroup']);

  tabGroups.all = [group1, group2];
  group1.tabs = [receiptTab];
  group1.activeTab = receiptTab;
  group2.tabs = [artifactTab1];
  group2.activeTab = artifactTab1;
  tabGroups.activeTabGroup = group1;

  commands.length = 0;
  const externalFile = path.join(fx.base, 'code.go');
  fs.writeFileSync(externalFile, 'package main\n');
  const artifactTab2 = { input: { uri: vscode.Uri.file(externalFile) }, isPreview: false };
  group1.tabs = [receiptTab, artifactTab2];
  await layout.handleChange({ opened: [artifactTab2], closed: [], changed: [] });
  expect(commands).toEqual([]);
  group1.activeTab = artifactTab2;
  await layout.handleChange({ opened: [], closed: [], changed: [artifactTab2] });
  expect(commands).toHaveLength(1);
  expect(commands[0]?.cmd).toBe('moveActiveEditor');
  expect(commands[0]?.args[0]).toEqual({ to: 'position', by: 'group', value: vscode.ViewColumn.Two });

  commands.length = 0;
  const receiptBTab = { input: { uri: vscode.Uri.file(fx.receiptB) }, isPreview: false };
  group2.tabs = [artifactTab1, receiptBTab];
  group2.activeTab = receiptBTab;
  tabGroups.activeTabGroup = group2;
  await layout.handleChange({ opened: [receiptBTab], closed: [], changed: [] });
  expect(commands).toHaveLength(1);
  expect(commands[0]?.cmd).toBe('moveActiveEditor');
  expect(commands[0]?.args[0]).toEqual({ to: 'position', by: 'group', value: vscode.ViewColumn.One });

  commands.length = 0;
  const draggedTab = { input: { uri: vscode.Uri.file(fx.notesA) }, isPreview: false };
  group1.tabs = [receiptTab, draggedTab];
  group1.activeTab = draggedTab;
  tabGroups.activeTabGroup = group1;
  await layout.handleChange({ opened: [draggedTab], closed: [artifactTab1], changed: [] });
  expect(commands).toEqual([]);

  commands.length = 0;
  group2.tabs = [artifactTab2];
  group2.activeTab = artifactTab2;
  tabGroups.activeTabGroup = group2;
  await layout.handleChange({ opened: [], closed: [], changed: [artifactTab2] });
  expect(commands).toEqual([]);

  // Different VsTab wrapper object identity between opened and changed events
  // must still route external artifacts opened alongside a receipt to Column Two.
  commands.length = 0;
  const externalFile2 = path.join(fx.base, 'service.ts');
  fs.writeFileSync(externalFile2, 'export const ok = true;\n');
  const openedWrapper = { input: { uri: vscode.Uri.file(externalFile2) }, isPreview: true };
  const changedWrapper = { input: { uri: vscode.Uri.file(externalFile2) }, isPreview: true };
  group1.tabs = [receiptTab, openedWrapper];
  group1.activeTab = receiptTab;
  tabGroups.activeTabGroup = group1;
  await layout.handleChange({ opened: [openedWrapper], closed: [], changed: [] });
  expect(commands).toEqual([]);
  group1.tabs = [receiptTab, changedWrapper];
  group1.activeTab = changedWrapper;
  await layout.handleChange({ opened: [], closed: [], changed: [changedWrapper] });
  expect(commands).toHaveLength(1);
  expect(commands[0]?.cmd).toBe('moveActiveEditor');
  expect(commands[0]?.args[0]).toEqual({ to: 'position', by: 'group', value: vscode.ViewColumn.Two });

  // Secondary Inbox workspace file activated via preview replacement (changed only,
  // not opened) still routes to Column Two when Column One has a receipt.
  commands.length = 0;
  const indexMd = path.join(fx.workspace, 'projects', 'INDEX.md');
  fs.mkdirSync(path.dirname(indexMd), { recursive: true });
  fs.writeFileSync(indexMd, '# Projects\n');
  const indexTab = { input: { uri: vscode.Uri.file(indexMd) }, isPreview: true };
  group1.tabs = [receiptTab, indexTab];
  group1.activeTab = indexTab;
  tabGroups.activeTabGroup = group1;
  await layout.handleChange({ opened: [], closed: [], changed: [indexTab] });
  expect(commands).toHaveLength(1);
  expect(commands[0]?.cmd).toBe('moveActiveEditor');
  expect(commands[0]?.args[0]).toEqual({ to: 'position', by: 'group', value: vscode.ViewColumn.Two });

  // Hard-linked view receipts under action/ are recognized as primary documents
  // (stay in Column One, never misrouted to Column Two).
  commands.length = 0;
  const actionDir = path.join(fx.workspace, 'action');
  fs.mkdirSync(actionDir, { recursive: true });
  const hardlinkView = path.join(actionDir, 'task-a.md');
  fs.linkSync(fx.receiptA, hardlinkView);
  expect(store.getTask(hardlinkView)?.receipt).toBe(fx.receiptA);
  expect(pasteContext(hardlinkView, store)).toMatchObject({ receipt: fx.receiptA });
  const hardlinkTab = { input: { uri: vscode.Uri.file(hardlinkView) }, isPreview: false };
  group2.tabs = [artifactTab1, hardlinkTab];
  group2.activeTab = hardlinkTab;
  tabGroups.activeTabGroup = group2;
  await layout.handleChange({ opened: [hardlinkTab], closed: [], changed: [] });
  expect(commands).toHaveLength(1);
  expect(commands[0]?.cmd).toBe('moveActiveEditor');
  expect(commands[0]?.args[0]).toEqual({ to: 'position', by: 'group', value: vscode.ViewColumn.One });

  layout.dispose();
});
