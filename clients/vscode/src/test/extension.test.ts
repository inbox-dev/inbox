import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { afterEach, expect, test } from 'vitest';
import { activate, progressUri } from '../extension.ts';
import { openLinkBeside } from '../links.ts';
import {
  createMockVscode,
  createWorkspaceFixture,
  makeDataTransfer,
  makeTextDocument,
} from './mock-vscode.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});
const registerCleanup = (fn: () => void) => cleanups.push(fn);

const vscodeDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');

test('package manifest defines inbox-dev.inbox extension and complete bilingual NLS', () => {
  const pkg = JSON.parse(fs.readFileSync(path.join(vscodeDir, 'package.json'), 'utf8')) as any;
  const nlsEn = JSON.parse(fs.readFileSync(path.join(vscodeDir, 'package.nls.json'), 'utf8')) as Record<
    string,
    string
  >;
  const nlsZh = JSON.parse(fs.readFileSync(path.join(vscodeDir, 'package.nls.zh-cn.json'), 'utf8')) as Record<
    string,
    string
  >;

  expect(pkg.name).toBe('inbox');
  expect(pkg.publisher).toBe('inbox-dev');
  expect(pkg.engines.vscode).toBe('^1.90.0');
  expect(pkg.contributes.configurationDefaults?.['markdown.copyFiles.destination']?.['**/inbox/new.md']).toBe(
    // biome-ignore lint/suspicious/noTemplateCurlyInString: VS Code configuration variable syntax
    '${documentDirName}/attach/${unixTime}-${fileName}',
  );
  const svg = fs.readFileSync(path.join(vscodeDir, 'icons', 'inbox.svg'), 'utf8');
  expect(svg).toContain('width="24"');
  expect(svg).toContain('height="24"');
  expect(pkg.contributes.commands.every((cmd: { command: string }) => cmd.command.startsWith('inbox.'))).toBe(
    true,
  );

  const tokens = [...JSON.stringify(pkg).matchAll(/%([a-zA-Z0-9._-]+)%/g)].map((match) => match[1]!);
  expect(tokens.length).toBeGreaterThan(0);
  for (const token of tokens) {
    expect(nlsEn[token], `Missing en NLS token: ${token}`).toBeTruthy();
    expect(nlsZh[token], `Missing zh-cn NLS token: ${token}`).toBeTruthy();
  }
});

test('DocumentLinkProvider and openLinkBeside open artifacts in ViewColumn.Two with preserveFocus and line reveal', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en' });
  const { store } = activate({ subscriptions: [] }, vscode, { home: fx.home });

  expect(state.linkProviders).toHaveLength(1);
  expect(state.linkProviders[0]?.selector).toBe('markdown');
  const provider = state.linkProviders[0]!.provider;

  const fileUri = pathToFileURL(fx.notesA).href;
  const docText = [
    '[attachments/notes.md](attachments/notes.md)',
    `[Line range](${fileUri}#L2-L3)`,
    '[Web](https://example.com)',
    '[Heading](#section)',
    '[Unsupported](custom://open)',
  ].join('\n');
  const doc = makeTextDocument(vscode, fx.receiptA, docText);
  const links = provider.provideDocumentLinks(doc);

  expect(links).toHaveLength(2);
  expect(links[0].range.start.line).toBe(0);
  expect(links[0].range.start.character).toBe('[attachments/notes.md]('.length);
  expect(links[0].tooltip).toBe('Open link beside receipt');

  const outsideDoc = makeTextDocument(vscode, path.join(fx.base, 'outside.md'), '[a](attachments/notes.md)');
  expect(provider.provideDocumentLinks(outsideDoc)).toEqual([]);

  const queryArgs = JSON.parse(decodeURIComponent(links[1].target.query));
  await state.commands.get('inbox.openLinkBeside')!(queryArgs[0]);

  expect(state.shownDocs).toHaveLength(1);
  expect(state.shownDocs[0]?.uri.fsPath).toBe(fx.notesA);
  expect(state.shownDocs[0]?.options.viewColumn).toBe(vscode.ViewColumn.Two);
  expect(state.shownDocs[0]?.options.preserveFocus).toBe(true);
  expect(state.shownDocs[0]?.options.preview).toBe(true);
  expect(state.shownDocs[0]?.options.selection.start.line).toBe(1);
  expect(state.shownDocs[0]?.options.selection.end.line).toBe(2);
  expect(state.revealedRanges).toHaveLength(1);
  expect(state.revealedRanges[0]?.revealType).toBe(vscode.TextEditorRevealType.InCenter);

  await openLinkBeside(vscode, store, { href: `${fileUri}:3:4`, source: fx.receiptA });
  expect(state.shownDocs[1]?.options.selection.start.line).toBe(2);
  expect(state.shownDocs[1]?.options.selection.start.character).toBe(3);

  await openLinkBeside(vscode, store, { href: 'https://example.com/path', source: fx.receiptA });
  expect(state.externalUrls).toHaveLength(1);
});

test('DocumentPasteEditProvider handles images, text/uri-list files, long text, and leaves short text untouched', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en', threshold: 100 });
  activate({ subscriptions: [] }, vscode, { home: fx.home });

  expect(state.pasteProviders).toHaveLength(1);
  const { selector, provider, metadata } = state.pasteProviders[0]!;
  expect(selector).toBe('markdown');
  expect(metadata.providedPasteEditKinds).toHaveLength(1);
  expect(metadata.pasteMimeTypes).toContain('image/png');
  expect(metadata.pasteMimeTypes).toContain('text/uri-list');
  expect(metadata.pasteMimeTypes).toContain('text/plain');

  const receiptDoc = makeTextDocument(vscode, fx.receiptA, fs.readFileSync(fx.receiptA, 'utf8'));
  const newDoc = makeTextDocument(vscode, fx.newMd, fs.readFileSync(fx.newMd, 'utf8'));

  const imgEdits = await provider.provideDocumentPasteEdits(
    receiptDoc,
    [],
    makeDataTransfer({
      'image/png': { asFile: () => ({ name: 'shot.png', data: async () => Uint8Array.from([1, 2, 3, 4]) }) },
    }),
  );
  expect(imgEdits).toHaveLength(1);
  const resolvedImg = provider.resolveDocumentPasteEdit(imgEdits[0]);
  expect(resolvedImg.insertText).toMatch(/^!\[shot\.png\]\(attachments\/[0-9a-f-]+-shot\.png\)$/);
  expect(resolvedImg.insertText.includes('vscode://')).toBe(false);

  const newImgEdits = await provider.provideDocumentPasteEdits(
    newDoc,
    [],
    makeDataTransfer({
      'image/png': { asFile: () => ({ name: 'intake.png', data: async () => Uint8Array.from([5, 6]) }) },
    }),
  );
  expect(newImgEdits).toHaveLength(1);
  const resolvedNewImg = provider.resolveDocumentPasteEdit(newImgEdits[0]);
  expect(resolvedNewImg.insertText).toMatch(
    /^!\[intake\.png\]\(\.inbox\/queue\/\.attachments\/[0-9a-f-]+-intake\.png\)$/,
  );

  const sampleFile = path.join(fx.base, 'spec.pdf');
  fs.writeFileSync(sampleFile, 'PDF-DATA');
  const uriEdits = await provider.provideDocumentPasteEdits(
    receiptDoc,
    [],
    makeDataTransfer({
      'text/uri-list': {
        asString: async () => `# comment\n${pathToFileURL(sampleFile).href}\nhttps://example.com/ignored\n`,
      },
      'image/png': { asFile: () => ({ name: 'icon.png', data: async () => Uint8Array.from([9]) }) },
    }),
  );
  expect(uriEdits).toHaveLength(1);
  const resolvedUri = provider.resolveDocumentPasteEdit(uriEdits[0]);
  expect(resolvedUri.insertText).toMatch(/^\[spec\.pdf\]\(attachments\/[0-9a-f-]+-spec\.pdf\)$/);

  const longText = 'x'.repeat(101);
  const longEdits = await provider.provideDocumentPasteEdits(
    receiptDoc,
    [],
    makeDataTransfer({ 'text/plain': { asString: async () => longText } }),
  );
  expect(longEdits).toHaveLength(1);
  const resolvedLong = provider.resolveDocumentPasteEdit(longEdits[0]);
  expect(resolvedLong.insertText).toMatch(
    /^\[pasted-text\.txt\]\(attachments\/[0-9a-f-]+-pasted-text\.txt\)$/,
  );

  const shortEdits = await provider.provideDocumentPasteEdits(
    receiptDoc,
    [],
    makeDataTransfer({ 'text/plain': { asString: async () => 'x'.repeat(100) } }),
  );
  expect(shortEdits).toBeUndefined();

  const outsideDoc = makeTextDocument(vscode, path.join(fx.base, 'random.md'), 'hello');
  const outsideEdits = await provider.provideDocumentPasteEdits(
    outsideDoc,
    [],
    makeDataTransfer({ 'text/plain': { asString: async () => longText } }),
  );
  expect(outsideEdits).toBeUndefined();
});

test('sidebar task tree mirrors workspace work-view buckets (action/doing/done/later) and refreshes', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  activate({ subscriptions: [] }, vscode, { home: fx.home });

  const tree = state.treeProviders.get('inbox.tasks');
  expect(tree).toBeTruthy();
  const groups = tree.getChildren();
  expect(groups.map((item: any) => item.label)).toEqual(['action', 'doing', 'done', 'later']);
  const action = groups.find((item: any) => item.bucket === 'action');
  expect(action.label).toBe('action');
  expect(action.description).toBe('1');
  expect(action.collapsibleState).toBe(vscode.TreeItemCollapsibleState.Expanded);
  const later = groups.find((item: any) => item.bucket === 'later');
  expect(later.collapsibleState).toBe(vscode.TreeItemCollapsibleState.Collapsed);

  const tasks = tree.getChildren(action);
  expect(tasks).toHaveLength(1);
  expect(tasks[0].label).toBe('Alpha Task');
  expect(tasks[0].contextValue).toBe('inbox-task-needs-you');
  expect(tasks[0].command.command).toBe('inbox.openReceipt');
  expect(tasks[0].command.title).toBe('打开回执');

  const viewDir = path.join(fx.workspace, 'action');
  fs.mkdirSync(viewDir, { recursive: true });
  const viewLink = path.join(viewDir, 'Alpha Task.md');
  fs.symlinkSync(path.relative(viewDir, fx.receiptA), viewLink);
  await state.commands.get('inbox.openReceipt')!(fx.receiptA);
  expect(state.shownDocs.at(-1)?.uri.fsPath).toBe(viewLink);
  const minimalStore = {
    getTask: (p: any) => (p === fx.receiptA ? ({ receipt: fx.receiptA } as any) : undefined),
    workspaceFor: () => ({ root: fx.workspace, kind: 'inbox' as const, label: 'Inbox' }),
  };
  await openLinkBeside(vscode, minimalStore, { href: 'attachments/notes.md', source: viewLink });
  expect(state.shownDocs.at(-1)?.uri.fsPath).toBe(fx.notesA);
  await openLinkBeside(vscode, minimalStore, {
    href: '/.inbox/tasks/alpha/attachments/notes.md',
    source: viewLink,
  });
  expect(state.shownDocs.at(-1)?.uri.fsPath).toBe(fx.notesA);

  // Runtime logs open via virtual URIs so VS Code Explorer never auto-reveals .inbox/
  await openLinkBeside(vscode, minimalStore, {
    href: '/.inbox/tasks/beta/.run/progress.log',
    source: viewLink,
  });
  expect(state.shownDocs.at(-1)?.uri.scheme).toBe('inbox-progress');
  await openLinkBeside(vscode, minimalStore, {
    href: '/.inbox/tasks/beta/.run/chat.md',
    source: viewLink,
  });
  expect(state.shownDocs.at(-1)?.uri.scheme).toBe('inbox-view');

  // Review / Governance View: inbox.projects groups tasks by project
  const projectsTree = state.treeProviders.get('inbox.projects');
  expect(projectsTree).toBeTruthy();
  const projectNodes = projectsTree.getChildren();
  expect(projectNodes).toHaveLength(1);
  expect(projectNodes[0].label).toBe('inbox');
  const sections = projectsTree.getChildren(projectNodes[0]);
  const activeSection = sections.find((s: any) => s.sectionKind === 'active');
  expect(activeSection?.label).toBe('active');
  expect(sections.find((s: any) => s.sectionKind === 'archived')?.label).toBe('archive');
  const activeProjectTasks = projectsTree.getChildren(activeSection);
  expect(activeProjectTasks.map((t: any) => t.description).sort()).toEqual(['action', 'doing']);

  const doing = groups.find((item: any) => item.bucket === 'doing');
  expect(doing.description).toBe('1');
  expect(tree.getChildren(doing)[0].contextValue).toBe('inbox-task-running');

  let changed = 0;
  tree.onDidChangeTreeData(() => {
    changed++;
  });
  state.commands.get('inbox.refresh')!();
  expect(changed).toBe(1);
});

test('save-triggered reply queueing atomically queues new replies once and supports commands', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en' });
  activate({ subscriptions: [] }, vscode, { home: fx.home });

  const replyDir = path.join(path.dirname(fx.receiptA), '.run', 'reply-inbox');
  const initialDoc = makeTextDocument(
    vscode,
    fx.receiptA,
    '---\nstatus: needs-you\n---\n\n## Your reply\n\nExisting\n',
  );
  for (const fn of state.openDocListeners) fn(initialDoc);
  for (const fn of state.saveDocListeners) fn(initialDoc);
  expect(fs.existsSync(replyDir)).toBe(false);

  const updatedDoc = makeTextDocument(
    vscode,
    fx.receiptA,
    '---\nstatus: needs-you\n---\n\n## Your reply\n\nShip it now\n',
  );
  for (const fn of state.saveDocListeners) fn(updatedDoc);
  const queued = fs.readdirSync(replyDir);
  expect(queued).toHaveLength(1);
  expect(fs.readFileSync(path.join(replyDir, queued[0]!), 'utf8')).toBe('Ship it now');

  for (const fn of state.saveDocListeners) fn(updatedDoc);
  expect(fs.readdirSync(replyDir)).toHaveLength(1);

  await state.commands.get('inbox.setStatus')!(fx.receiptA, 'later');
  expect(fs.readdirSync(replyDir)).toHaveLength(2);

  state.activeTextEditor = {
    document: makeTextDocument(
      vscode,
      fx.receiptA,
      '---\nstatus: needs-you\n---\n\n## Your reply\n\nManual submit\n',
    ),
  };
  await state.commands.get('inbox.submitReply')!(fx.receiptA);
  expect(fs.readdirSync(replyDir)).toHaveLength(3);
  expect(state.infoMessages).toContain('Reply queued');
  expect(state.errorMessages).toEqual([]);
});

test('inbox-progress virtual document provider serves live tail and refreshes on watcher events', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en' });
  activate({ subscriptions: [] }, vscode, { home: fx.home });

  const provider = state.contentProviders.get('inbox-progress');
  expect(provider).toBeTruthy();

  await state.commands.get('inbox.openProgress')!(fx.receiptB);
  expect(state.shownDocs).toHaveLength(1);
  expect(state.shownDocs[0]?.uri.scheme).toBe('inbox-progress');
  expect(state.shownDocs[0]?.uri.path).toBe(fx.progressB);

  const uri = progressUri(vscode, fx.progressB);
  expect(provider.provideTextDocumentContent(uri)).toBe('step 1\nstep 2\n');

  const changedUris: any[] = [];
  provider.onDidChange((changed: any) => changedUris.push(changed));

  fs.appendFileSync(fx.progressB, 'step 3\n');
  const progressWatcher = state.watchers.find(
    (w) => w.pattern.pattern === '.inbox/tasks/*/.run/progress.log',
  );
  expect(progressWatcher).toBeTruthy();
  progressWatcher.fireChange(vscode.Uri.file(fx.progressB));

  expect(changedUris).toHaveLength(1);
  expect(changedUris[0].scheme).toBe('inbox-progress');
  expect(changedUris[0].path).toBe(fx.progressB);
  expect(provider.provideTextDocumentContent(uri)).toBe('step 1\nstep 2\nstep 3\n');
});

test('symlinked view saves queue replies, session.json refreshes titles, and vscode://file links open beside', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  activate({ subscriptions: [] }, vscode, { home: fx.home });

  const freshDir = path.join(fx.workspace, '.inbox', 'tasks', 'pending-fresh01');
  fs.mkdirSync(path.join(freshDir, '.run'), { recursive: true });
  const freshReceipt = path.join(freshDir, 'receipt.md');
  fs.writeFileSync(freshReceipt, '---\nstatus: review\n---\n\n## 你的答复\n');
  fs.writeFileSync(path.join(freshDir, '.run', 'session.json'), JSON.stringify({ title: 'fresh-title' }));
  fs.mkdirSync(path.join(fx.workspace, 'done'), { recursive: true });
  const viewLink = path.join(fx.workspace, 'done', 'fresh-title.md');
  fs.symlinkSync(path.join('..', '.inbox', 'tasks', 'pending-fresh01', 'receipt.md'), viewLink);

  const savedDoc = makeTextDocument(
    vscode,
    viewLink,
    '---\nstatus: review\n---\n\n## 你的答复\n\nFollow up\n',
  );
  for (const fn of state.saveDocListeners) fn(savedDoc);
  const replyDir = path.join(freshDir, '.run', 'reply-inbox');
  const queued = fs.readdirSync(replyDir);
  expect(queued).toHaveLength(1);
  expect(fs.readFileSync(path.join(replyDir, queued[0]!), 'utf8')).toBe('Follow up');

  const taskWatcher = state.watchers.find(
    (w) => w.pattern.pattern === '.inbox/tasks/*/{receipt.md,.run/session.json}',
  );
  expect(taskWatcher).toBeTruthy();

  const apiWatcher = state.watchers.find((w) => w.pattern.pattern === '.inbox/state/api.json');
  expect(apiWatcher).toBeTruthy();

  const provider = state.linkProviders[0]!.provider;
  const linkDoc = makeTextDocument(vscode, fx.receiptA, `[note](vscode://file${fx.notesA}#L2)\n`);
  const links = provider.provideDocumentLinks(linkDoc);
  expect(links).toHaveLength(1);
  const args = JSON.parse(decodeURIComponent(links[0].target.query));
  await state.commands.get('inbox.openLinkBeside')!(args[0]);
  expect(state.shownDocs).toHaveLength(1);
  expect(state.shownDocs[0]?.uri.fsPath).toBe(fs.realpathSync(fx.notesA));
  expect(state.shownDocs[0]?.options.viewColumn).toBe(vscode.ViewColumn.Two);
});
