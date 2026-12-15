import fs from 'node:fs';
import path from 'node:path';
import { afterEach, expect, test } from 'vitest';
import { TaskStore } from '../../../sdk/src/index.ts';
import { createSplitBinding } from '../binding.ts';
import { activate } from '../extension.ts';
import { createSplitLayout } from '../layout.ts';
import { openLinkBeside } from '../links.ts';
import { VISUAL_EDITOR_ID } from '../paste.ts';
import { createMockVscode, createWorkspaceFixture, makeTextDocument } from './mock-vscode.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});
const registerCleanup = (fn: () => void) => cleanups.push(fn);

function createMemoryMemento() {
  const map = new Map<string, unknown>();
  return {
    map,
    get<T>(key: string, defaultValue?: T): T | undefined {
      return map.has(key) ? (map.get(key) as T) : defaultValue;
    },
    async update(key: string, value: unknown) {
      map.set(key, value);
    },
  };
}

function setupSplitHarness(vscode: any) {
  const executed: Array<{ cmd: string; args: unknown[] }> = [];
  const contexts = new Map<string, unknown>();
  const closedTabs: any[] = [];
  const openedInCol2: Array<{ uri: any; options: any }> = [];
  const openedInCol1: Array<{ uri: any; options: any }> = [];

  const tabChanges = new vscode.EventEmitter();
  const groupChanges = new vscode.EventEmitter();
  const group1: any = { viewColumn: vscode.ViewColumn.One, tabs: [], activeTab: undefined };
  const group2: any = { viewColumn: vscode.ViewColumn.Two, tabs: [], activeTab: undefined };
  const tabGroups: any = {
    all: [group1, group2],
    activeTabGroup: group1,
    onDidChangeTabs: tabChanges.event,
    onDidChangeTabGroups: groupChanges.event,
    async close(tab: any) {
      closedTabs.push(tab);
      for (const grp of [group1, group2]) {
        const idx = grp.tabs.indexOf(tab);
        if (idx >= 0) {
          grp.tabs.splice(idx, 1);
          if (grp.activeTab === tab) grp.activeTab = grp.tabs[0];
        }
      }
      return true;
    },
  };
  vscode.window.tabGroups = tabGroups;

  vscode.commands.executeCommand = async (cmd: string, ...args: unknown[]) => {
    executed.push({ cmd, args });
    if (cmd === 'setContext' && typeof args[0] === 'string') {
      contexts.set(args[0], args[1]);
    }
    if (cmd === 'vscode.open') {
      const uri = args[0] as any;
      const opts = (args[1] as any) || {};
      if (opts.viewColumn === vscode.ViewColumn.Two) {
        openedInCol2.push({ uri, options: opts });
        let tab = group2.tabs.find((t: any) => t.input?.uri?.fsPath === uri.fsPath);
        if (!tab) {
          tab = { input: { uri }, isPreview: Boolean(opts.preview), isPinned: false, isDirty: false };
          group2.tabs.push(tab);
        }
        group2.activeTab = tab;
      } else if (opts.viewColumn === vscode.ViewColumn.One) {
        openedInCol1.push({ uri, options: opts });
        let tab = group1.tabs.find((t: any) => t.input?.uri?.fsPath === uri.fsPath);
        if (!tab) {
          tab = { input: { uri }, isPreview: Boolean(opts.preview), isPinned: false, isDirty: false };
          group1.tabs.push(tab);
        }
        group1.activeTab = tab;
        if (!opts.preserveFocus) tabGroups.activeTabGroup = group1;
      }
    }
    if (cmd === 'workbench.action.focusFirstEditorGroup') {
      tabGroups.activeTabGroup = group1;
    }
    if (cmd === 'workbench.action.focusSecondEditorGroup') {
      tabGroups.activeTabGroup = group2;
    }
    return true;
  };

  return {
    executed,
    contexts,
    closedTabs,
    openedInCol1,
    openedInCol2,
    group1,
    group2,
    tabGroups,
    tabChanges,
  };
}

test('three-tier binding resolves task path, explicit open provenance, unique receipt link, and ignores shared/unrelated files', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  setupSplitHarness(vscode);

  const artifactsDir = path.join(fx.workspace, 'projects', 'j-ai', 'artifacts');
  fs.mkdirSync(artifactsDir, { recursive: true });
  const checklistHtml = path.join(artifactsDir, 'coco-checklist.html');
  const uniqueHtml = path.join(artifactsDir, 'unique-only-alpha.html');
  const sharedMd = path.join(artifactsDir, 'shared.md');
  const unrelatedMd = path.join(artifactsDir, 'random.md');
  fs.writeFileSync(checklistHtml, '<h1>Checklist</h1>');
  fs.writeFileSync(uniqueHtml, '<h1>Unique</h1>');
  fs.writeFileSync(sharedMd, '# Shared');
  fs.writeFileSync(unrelatedMd, '# Random');

  fs.writeFileSync(
    fx.receiptA,
    [
      '---',
      'status: needs-you',
      '---',
      '## 摘要',
      'Alpha summary',
      '## 产物',
      '- [Checklist](/projects/j-ai/artifacts/coco-checklist.html)',
      '- [Unique](/projects/j-ai/artifacts/unique-only-alpha.html)',
      '- [Shared](/projects/j-ai/artifacts/shared.md)',
      '## 回复',
      '',
    ].join('\n'),
  );
  fs.writeFileSync(
    fx.receiptB,
    [
      '---',
      'status: running',
      '---',
      '## 摘要',
      'Beta summary',
      '## 产物',
      '- [Shared](/projects/j-ai/artifacts/shared.md)',
      '## 回复',
      '',
    ].join('\n'),
  );

  const store = new TaskStore([fx.workspace], fx.home);
  const memento = createMemoryMemento();
  const binding = createSplitBinding(vscode, store, {
    language: () => 'zh',
    syncMode: () => 'task-scoped',
    workspaceState: memento,
    syncDebounceMs: 0,
  });

  // Tier 1: deterministic path inside .inbox/tasks/alpha/ and virtual progress URI
  expect(binding.resolveOwnerTask(vscode.Uri.file(fx.notesA))?.id).toBe('alpha');
  expect(
    binding.resolveOwnerTask(vscode.Uri.from({ scheme: 'inbox-progress', path: fx.progressB }))?.id,
  ).toBe('beta');

  // Tier 3: unique receipt link resolves to alpha; shared & unrelated stay unbound
  expect(binding.resolveOwnerTask(vscode.Uri.file(uniqueHtml))?.id).toBe('alpha');
  expect(binding.resolveOwnerTask(vscode.Uri.file(sharedMd))).toBeUndefined();
  expect(binding.resolveOwnerTask(vscode.Uri.file(unrelatedMd))).toBeUndefined();

  // Tier 2: explicit openLinkBeside binds shared file to the task it was opened from and persists
  await openLinkBeside(
    vscode,
    store,
    { href: '/projects/j-ai/artifacts/shared.md', source: fx.receiptA },
    { binding },
  );
  expect(binding.resolveOwnerTask(vscode.Uri.file(sharedMd))?.id).toBe('alpha');
  expect(memento.map.has('inbox.artifactBindings.v1')).toBe(true);

  // Tier 2: observeTabOpened binds URI-less Webview (e.g. HTML Live Preview) matching receipt link basename
  const taskA = store.tasks.find((t) => t.id === 'alpha')!;
  const webviewTab = { label: 'coco-checklist.html', input: { viewType: 'ms-vscode.live-server' } };
  binding.observeTabOpened(webviewTab, taskA);
  expect(binding.resolveOwnerTask(webviewTab)?.id).toBe('alpha');

  // Unrelated manually opened file is NOT falsely bound when observed
  const unrelatedTab = { input: { uri: vscode.Uri.file(unrelatedMd) } };
  binding.observeTabOpened(unrelatedTab, taskA);
  expect(binding.resolveOwnerTask(unrelatedTab)).toBeUndefined();

  binding.dispose();
});

test('Mode A task-scoped sync stashes/closes clean unpinned artifacts on left switch, preserves pinned/dirty/unrelated tabs, and restores on return', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  const h = setupSplitHarness(vscode);

  const scratchA2 = path.join(fx.workspace, '.inbox', 'tasks', 'alpha', 'attachments', 'pinned.md');
  const dirtyA = path.join(fx.workspace, '.inbox', 'tasks', 'alpha', 'attachments', 'dirty.md');
  const unrelated = path.join(fx.workspace, 'projects', 'manual.md');
  fs.mkdirSync(path.dirname(unrelated), { recursive: true });
  fs.writeFileSync(scratchA2, '# Pinned\n');
  fs.writeFileSync(dirtyA, '# Dirty\n');
  fs.writeFileSync(unrelated, '# Manual\n');

  const store = new TaskStore([fx.workspace], fx.home);
  const binding = createSplitBinding(vscode, store, {
    language: () => 'zh',
    syncMode: () => 'task-scoped',
    syncDebounceMs: 0,
  });
  const layout = createSplitLayout(vscode, store, { binding });

  const tabAlpha = { input: { uri: vscode.Uri.file(fx.receiptA) }, isPreview: false };
  const tabBeta = { input: { uri: vscode.Uri.file(fx.receiptB) }, isPreview: false };
  const cleanArtA = { input: { uri: vscode.Uri.file(fx.notesA) }, isPinned: false, isDirty: false };
  const pinnedArtA = { input: { uri: vscode.Uri.file(scratchA2) }, isPinned: true, isDirty: false };
  const dirtyArtA = { input: { uri: vscode.Uri.file(dirtyA) }, isPinned: false, isDirty: true };
  const manualTab = { input: { uri: vscode.Uri.file(unrelated) }, isPinned: false, isDirty: false };

  h.group1.tabs = [tabAlpha, tabBeta];
  h.group1.activeTab = tabAlpha;
  h.group2.tabs = [cleanArtA, pinnedArtA, dirtyArtA, manualTab];
  h.group2.activeTab = cleanArtA;
  h.tabGroups.activeTabGroup = h.group1;

  // Initial settle establishes alpha
  await layout.handleChange();
  expect(h.closedTabs).toHaveLength(0);

  // Switch Left: alpha -> beta
  h.group1.activeTab = tabBeta;
  await layout.handleChange({ opened: [], closed: [], changed: [tabBeta] });

  // Only cleanArtA is closed; pinnedArtA, dirtyArtA, and manualTab stay untouched!
  expect(h.closedTabs).toEqual([cleanArtA]);
  expect(h.group2.tabs).toEqual([pinnedArtA, dirtyArtA, manualTab]);

  // Switch Left back: beta -> alpha restores cleanArtA in Column Two with preserveFocus
  h.openedInCol2.length = 0;
  h.group1.activeTab = tabAlpha;
  await layout.handleChange({ opened: [], closed: [], changed: [tabAlpha] });
  expect(h.openedInCol2.some((o) => o.uri.fsPath === fx.notesA && o.options.preserveFocus === true)).toBe(
    true,
  );

  layout.dispose();
  binding.dispose();
});

test('Mode A debounce preserves intermediate task slots during rapid left tab flipping', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode } = createMockVscode({ roots: [fx.workspace], language: 'en' });
  const h = setupSplitHarness(vscode);

  const taskGamma = path.join(fx.workspace, '.inbox', 'tasks', 'gamma');
  fs.mkdirSync(path.join(taskGamma, '.run'), { recursive: true });
  const receiptG = path.join(taskGamma, 'receipt.md');
  fs.writeFileSync(receiptG, '---\nstatus: review\n---\n## Summary\nGamma\n\n## Reply\n');
  fs.writeFileSync(
    path.join(taskGamma, '.run', 'session.json'),
    JSON.stringify({ title: 'Gamma', project: 'inbox' }),
  );

  const artB = path.join(fx.workspace, '.inbox', 'tasks', 'beta', 'attachments', 'spec-b.md');
  fs.mkdirSync(path.dirname(artB), { recursive: true });
  fs.writeFileSync(artB, '# Spec B\n');

  const memento = createMemoryMemento();
  await memento.update('inbox.taskRightSlots.v1', {
    beta: {
      entries: [{ key: `file:${fs.realpathSync(artB)}`, scheme: 'file', path: artB }],
      activeKey: `file:${fs.realpathSync(artB)}`,
    },
  });

  const store = new TaskStore([fx.workspace], fx.home);
  const binding = createSplitBinding(vscode, store, {
    language: () => 'en',
    syncMode: () => 'task-scoped',
    workspaceState: memento,
    syncDebounceMs: 30,
  });

  const tabAlpha = { input: { uri: vscode.Uri.file(fx.receiptA) }, isPreview: false };
  const tabBeta = { input: { uri: vscode.Uri.file(fx.receiptB) }, isPreview: false };
  const tabGamma = { input: { uri: vscode.Uri.file(receiptG) }, isPreview: false };
  const cleanArtA = { input: { uri: vscode.Uri.file(fx.notesA) }, isPinned: false, isDirty: false };

  h.group1.tabs = [tabAlpha, tabBeta, tabGamma];
  h.group1.activeTab = tabAlpha;
  h.group2.tabs = [cleanArtA];
  h.group2.activeTab = cleanArtA;
  h.tabGroups.activeTabGroup = h.group1;

  await binding.handleLayoutSettled();

  // Rapid flip: alpha -> beta -> gamma within debounce window
  h.group1.activeTab = tabBeta;
  await binding.handleLayoutSettled();
  h.group1.activeTab = tabGamma;
  await binding.handleLayoutSettled();

  await new Promise((r) => setTimeout(r, 60));
  expect(h.closedTabs).toEqual([cleanArtA]);

  // Switch to beta and verify beta's pre-saved slot was NOT wiped by the rapid flip
  h.openedInCol2.length = 0;
  h.group1.activeTab = tabBeta;
  await binding.handleLayoutSettled();
  await new Promise((r) => setTimeout(r, 60));
  expect(h.openedInCol2.some((o) => o.uri.fsPath === artB)).toBe(true);

  binding.dispose();
});

test('Mode B follow-focus pulls left pane to match focused right artifact unless left receipt has unsaved draft', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en' });
  const h = setupSplitHarness(vscode);

  const store = new TaskStore([fx.workspace], fx.home);
  const binding = createSplitBinding(vscode, store, {
    language: () => 'en',
    syncMode: () => 'follow-focus',
    syncDebounceMs: 0,
  });

  const tabAlpha = { input: { uri: vscode.Uri.file(fx.receiptA) }, isPreview: false };
  const tabBeta = { input: { uri: vscode.Uri.file(fx.receiptB) }, isPreview: false };
  const artAlpha = { input: { uri: vscode.Uri.file(fx.notesA) }, isPreview: false };

  h.group1.tabs = [tabAlpha, tabBeta];
  h.group1.activeTab = tabBeta;
  h.group2.tabs = [artAlpha];
  h.group2.activeTab = artAlpha;
  h.tabGroups.activeTabGroup = h.group1;
  await binding.handleLayoutSettled();

  // Case 1: Left (beta) has unsaved reply draft -> focusing right (alpha artifact) must NOT yank left
  state.textDocuments = [
    makeTextDocument(
      vscode,
      fx.receiptB,
      '---\nstatus: running\n---\n## Summary\nBeta\n\n## Your reply\n\nUnsaved draft\n',
    ),
  ];
  h.tabGroups.activeTabGroup = h.group2;
  await binding.handleLayoutSettled();
  expect(h.openedInCol1).toHaveLength(0);

  // Case 2: Left (beta) is clean -> focusing right (alpha artifact) switches left to alpha with preserveFocus
  state.textDocuments = [
    makeTextDocument(vscode, fx.receiptB, '---\nstatus: running\n---\n## Summary\nBeta\n\n## Your reply\n\n'),
  ];
  await binding.handleLayoutSettled();
  expect(h.openedInCol1).toHaveLength(1);
  expect(h.openedInCol1[0]?.uri.fsPath).toBe(fx.receiptA);
  expect(h.openedInCol1[0]?.options.preserveFocus).toBe(true);

  binding.dispose();
});

test('mismatch guard shows status bar warning, ≠ tab decoration, typing warning with draft transfer, and Cmd+S modal guard', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  const h = setupSplitHarness(vscode);

  let docBText = '---\nstatus: running\n---\n## 摘要\nBeta\n\n## 回复\n\n';
  let docBSaved = 0;
  const docB: any = {
    uri: vscode.Uri.file(fx.receiptB),
    isDirty: true,
    getText: () => docBText,
    positionAt: (offset: number) => makeTextDocument(vscode, fx.receiptB, docBText).positionAt(offset),
    save: async () => {
      docBSaved++;
      return true;
    },
  };
  let docAText = fs.readFileSync(fx.receiptA, 'utf8');
  const docA: any = {
    uri: vscode.Uri.file(fx.receiptA),
    isDirty: false,
    getText: () => docAText,
    positionAt: (offset: number) => makeTextDocument(vscode, fx.receiptA, docAText).positionAt(offset),
  };
  state.textDocuments = [docA, docB];
  vscode.workspace.openTextDocument = async (uri: any) => (uri.fsPath === fx.receiptA ? docA : docB);
  vscode.workspace.applyEdit = async (edit: any) => {
    for (const op of edit.ops) {
      if (op.uri.fsPath === fx.receiptB && op.type === 'replace') {
        docBText = '---\nstatus: running\n---\n## 摘要\nBeta\n\n## 回复\n\n';
      } else if (op.uri.fsPath === fx.receiptA && op.type === 'insert') {
        docAText += op.text;
      }
    }
    return true;
  };

  const store = new TaskStore([fx.workspace], fx.home);
  const binding = createSplitBinding(vscode, store, {
    language: () => 'zh',
    syncMode: () => 'warn-only',
    syncDebounceMs: 0,
  });

  const tabBeta = { input: { uri: vscode.Uri.file(fx.receiptB) }, isPreview: false };
  const artAlpha = { input: { uri: vscode.Uri.file(fx.notesA) }, isPinned: true, isDirty: false };
  h.group1.tabs = [tabBeta];
  h.group1.activeTab = tabBeta;
  h.group2.tabs = [artAlpha];
  h.group2.activeTab = artAlpha;
  h.tabGroups.activeTabGroup = h.group1;

  binding.refreshIndicators();

  // Context, status bar warning background, and FileDecoration ≠ badge
  expect(h.contexts.get('inbox.splitMismatch')).toBe(true);
  const statusBar = state.statusBarItems[0];
  expect(statusBar.visible).toBe(true);
  expect(statusBar.text).toContain('≠');
  expect(statusBar.backgroundColor?.id).toBe('statusBarItem.warningBackground');
  expect(statusBar.command).toBe('inbox.alignSplitToRight');

  const deco = state.fileDecorationProviders[0].provideFileDecoration(vscode.Uri.file(fx.notesA));
  expect(deco?.badge).toBe('≠');

  // Typing in beta while mismatched triggers non-blocking warning once; choosing "move draft" transfers draft to alpha
  docBText = '---\nstatus: running\n---\n## 摘要\nBeta\n\n## 回复\n\n修改 checklist 第二行\n';
  state.warningChoiceQueue.push((items) => items[0]); // "切去「Alpha Task」并搬运草稿"
  await binding.handleDocumentChanged(docB);
  expect(state.warningNotices).toHaveLength(1);
  expect(state.warningNotices[0]?.modal).toBe(false);
  expect(docAText).toContain('修改 checklist 第二行');
  expect(docBText).not.toContain('修改 checklist 第二行');
  expect(docBSaved).toBe(1);

  // Reset mismatch state for Cmd+S modal guard test
  h.group1.activeTab = tabBeta;
  docBText = '---\nstatus: running\n---\n## 摘要\nBeta\n\n## 回复\n\n发给 Alpha 的内容\n';
  binding.refreshIndicators();

  // 1) User cancels modal -> does NOT save
  h.executed.length = 0;
  state.warningChoiceQueue.push(undefined);
  expect(await binding.handleGuardedSave()).toBe(false);
  expect(h.executed.some((e) => e.cmd === 'workbench.action.files.save')).toBe(false);

  // 2) User chooses "Move & Send to Alpha" -> queues reply in alpha/.run/reply-inbox and clears beta
  state.warningChoiceQueue.push((items) => items[0]);
  expect(await binding.handleGuardedSave()).toBe(true);
  const alphaQueueDir = path.join(fx.workspace, '.inbox', 'tasks', 'alpha', '.run', 'reply-inbox');
  const queuedFiles = fs.readdirSync(alphaQueueDir);
  expect(queuedFiles).toHaveLength(1);
  expect(fs.readFileSync(path.join(alphaQueueDir, queuedFiles[0]!), 'utf8')).toBe('发给 Alpha 的内容');
  expect(docBText).not.toContain('发给 Alpha 的内容');

  // 3) User chooses "Send to Beta" -> acknowledges and calls native save
  h.group1.activeTab = tabBeta;
  docBText = '---\nstatus: running\n---\n## 摘要\nBeta\n\n## 回复\n\n真的发给 Beta\n';
  binding.refreshIndicators();
  h.executed.length = 0;
  state.warningChoiceQueue.push((items) => items[1]);
  expect(await binding.handleGuardedSave()).toBe(true);
  expect(h.executed.some((e) => e.cmd === 'workbench.action.files.save')).toBe(true);

  binding.dispose();
});

test('keyboard-first commands: switchTask, openReceiptLink, focusReply in visual editor & from right pane, toggleSplitFocus, quickAction keep + auto-advance, and window scoping', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  const h = setupSplitHarness(vscode);

  // Add a third pending task `gamma` so quickAction auto-advance has a next pending target.
  const taskGamma = path.join(fx.workspace, '.inbox', 'tasks', 'gamma');
  fs.mkdirSync(path.join(taskGamma, '.run'), { recursive: true });
  const receiptG = path.join(taskGamma, 'receipt.md');
  fs.writeFileSync(receiptG, '---\nstatus: review\n---\n## 摘要\nGamma\n\n## 回复\n\n');
  fs.writeFileSync(
    path.join(taskGamma, '.run', 'session.json'),
    JSON.stringify({ title: 'Gamma Task', project: 'inbox' }),
  );

  const oldDraft = path.join(fx.workspace, '.inbox', 'tasks', 'alpha', 'attachments', 'old.md');
  fs.writeFileSync(oldDraft, '# Old\n');
  fs.writeFileSync(
    fx.receiptA,
    [
      '---',
      'status: needs-you',
      '---',
      '## 摘要',
      'Alpha summary',
      '## 产物',
      '<details>',
      '<summary>更早产物（1）</summary>',
      '- [Old](attachments/old.md)',
      '</details>',
      '- [Primary Notes](attachments/notes.md)',
      '## 回复',
      '',
    ].join('\n'),
  );

  // Non-Inbox workspace window must keep inbox.inWorkspaceWindow = false (no keybinding hijack in code windows).
  (vscode.workspace as any).workspaceFolders = [{ uri: vscode.Uri.file(path.join(fx.base, 'other-repo')) }];
  const subs: any[] = [];
  activate({ subscriptions: subs }, vscode, { home: fx.home, syncDebounceMs: 0 });
  expect(h.contexts.get('inbox.inWorkspaceWindow')).toBe(false);
  for (const d of subs) d.dispose?.();

  // Inbox workspace window enables inbox.inWorkspaceWindow = true
  (vscode.workspace as any).workspaceFolders = [{ uri: vscode.Uri.file(fx.workspace) }];
  const subs2: any[] = [];
  activate({ subscriptions: subs2 }, vscode, { home: fx.home, syncDebounceMs: 0 });
  expect(h.contexts.get('inbox.inWorkspaceWindow')).toBe(true);

  const tabAlpha = {
    input: { uri: vscode.Uri.file(fx.receiptA), viewType: VISUAL_EDITOR_ID },
    isPreview: false,
  };
  const tabBeta = {
    input: { uri: vscode.Uri.file(fx.receiptB), viewType: VISUAL_EDITOR_ID },
    isPreview: false,
  };
  const artAlpha = { input: { uri: vscode.Uri.file(fx.notesA) }, isPreview: false };
  h.group1.tabs = [tabAlpha, tabBeta];
  h.group1.activeTab = tabAlpha;
  h.group2.tabs = [artAlpha];
  h.group2.activeTab = artAlpha;
  h.tabGroups.activeTabGroup = h.group1;

  // 1) openReceiptLink: picks #1 (current-round Primary Notes, NOT <details> Old) and resets inbox.quickPickOpen
  state.quickPickQueue.push((items: any[]) => items[0]);
  await state.commands.get('inbox.openReceiptLink')!();
  expect(h.contexts.get('inbox.quickPickOpen')).toBe(false);
  expect(h.openedInCol2.at(-1)?.uri.fsPath).toBe(fx.notesA);

  // 2) focusReply inside vscode.markdown.editor runs markdown.editor.cursorDocumentEnd
  h.executed.length = 0;
  await state.commands.get('inbox.focusReply')!();
  expect(h.executed.some((e) => e.cmd === 'markdown.editor.cursorDocumentEnd')).toBe(true);

  // 3) focusReply from right pane showing alpha's artifact while left is beta switches left to ALPHA (not beta!)
  h.group1.activeTab = tabBeta;
  h.tabGroups.activeTabGroup = h.group2;
  h.openedInCol1.length = 0;
  await state.commands.get('inbox.focusReply')!();
  expect(h.openedInCol1.at(-1)?.uri.fsPath).toBe(fx.receiptA);

  // 4) toggleSplitFocus bounces Group 1 <-> Group 2
  h.tabGroups.activeTabGroup = h.group1;
  await state.commands.get('inbox.toggleSplitFocus')!();
  expect(h.tabGroups.activeTabGroup).toBe(h.group2);
  await state.commands.get('inbox.toggleSplitFocus')!();
  expect(h.tabGroups.activeTabGroup).toBe(h.group1);

  // 5) switchTask opens picked task (new.md) in Group 1
  state.quickPickQueue.push((items: any[]) => items.find((i) => i.switchItem?.kind === 'new'));
  h.openedInCol1.length = 0;
  await state.commands.get('inbox.switchTask')!();
  expect(h.openedInCol1.at(-1)?.uri.fsPath).toBe(fx.newMd);

  // 6) quickAction executes English-only `keep` on alpha and auto-advances to gamma!
  h.group1.activeTab = tabAlpha;
  h.tabGroups.activeTabGroup = h.group1;
  h.openedInCol1.length = 0;
  state.quickPickQueue.push((items: any[]) => items.find((i) => i.action === 'keep'));
  await state.commands.get('inbox.quickAction')!();
  const alphaQueueDir = path.join(fx.workspace, '.inbox', 'tasks', 'alpha', '.run', 'reply-inbox');
  const queued = fs.readdirSync(alphaQueueDir);
  expect(queued).toHaveLength(1);
  expect(fs.readFileSync(path.join(alphaQueueDir, queued[0]!), 'utf8')).toBe('keep');
  expect(h.openedInCol1.at(-1)?.uri.fsPath).toBe(receiptG);

  // 7) openHub shows shortcut hints, surfaces mismatch align at #1, and runs inline actions/task switch directly
  h.group1.activeTab = tabBeta;
  h.group2.activeTab = artAlpha;
  h.tabGroups.activeTabGroup = h.group1;
  let capturedHubItems: any[] = [];
  state.quickPickQueue.push((items: any[]) => {
    capturedHubItems = items;
    return items[0]; // mismatch align item at top
  });
  h.openedInCol1.length = 0;
  await state.commands.get('inbox.openHub')!();
  expect(capturedHubItems[0]?.label).toContain('Alpha Task');
  expect(
    capturedHubItems.some(
      (i) =>
        String(i.description || '').includes('⌘⇧R') || String(i.description || '').includes('Ctrl+Shift+R'),
    ),
  ).toBe(true);
  expect(
    capturedHubItems.some(
      (i) =>
        String(i.description || '').includes('⌘⇧J') || String(i.description || '').includes('Ctrl+Shift+J'),
    ),
  ).toBe(true);
  expect(capturedHubItems.some((i) => String(i.label || '').includes('stop'))).toBe(true);
  expect(capturedHubItems.some((i) => String(i.label || '').includes('Gamma Task'))).toBe(true);
  expect(h.openedInCol1.at(-1)?.uri.fsPath).toBe(fx.receiptA);

  // When on alpha (which has artifact links), Hub shows ⌘⇧O open-artifact entry too
  h.group1.activeTab = tabAlpha;
  h.tabGroups.activeTabGroup = h.group1;
  state.quickPickQueue.push((items: any[]) => {
    capturedHubItems = items;
    return undefined;
  });
  await state.commands.get('inbox.openHub')!();
  expect(
    capturedHubItems.some(
      (i) =>
        String(i.description || '').includes('⌘⇧O') || String(i.description || '').includes('Ctrl+Shift+O'),
    ),
  ).toBe(true);

  for (const d of subs2) d.dispose?.();
});
