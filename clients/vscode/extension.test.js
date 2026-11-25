'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { activate, progressUri } = require('./extension');
const { openLinkBeside } = require('./links');

function createMockVscode({ roots = [], language = 'en', configLanguage = 'auto', threshold = 100 } = {}) {
  const state = {
    roots: [...roots],
    configLanguage,
    threshold,
    treeProviders: new Map(),
    linkProviders: [],
    pasteProviders: [],
    contentProviders: new Map(),
    commands: new Map(),
    openDocListeners: [],
    saveDocListeners: [],
    configListeners: [],
    watchers: [],
    shownDocs: [],
    revealedRanges: [],
    externalUrls: [],
    infoMessages: [],
    errorMessages: [],
    quickPickQueue: [],
    activeTextEditor: undefined,
    textDocuments: [],
  };

  class Uri {
    constructor({ scheme, path: uriPath, query = '', fsPath }) {
      this.scheme = scheme;
      this.path = uriPath;
      this.query = query;
      this.fsPath = fsPath ?? uriPath;
    }
    static file(filePath) {
      return new Uri({ scheme: 'file', path: filePath, fsPath: filePath });
    }
    static from(parts) {
      return new Uri({ scheme: parts.scheme, path: parts.path || '', query: parts.query || '', fsPath: parts.path || '' });
    }
    static parse(raw) {
      const idx = raw.indexOf(':');
      const scheme = idx >= 0 ? raw.slice(0, idx) : '';
      const rest = idx >= 0 ? raw.slice(idx + 1) : raw;
      const qIdx = rest.indexOf('?');
      const uriPath = qIdx >= 0 ? rest.slice(0, qIdx) : rest;
      const query = qIdx >= 0 ? rest.slice(qIdx + 1) : '';
      return new Uri({ scheme, path: uriPath, query, fsPath: uriPath });
    }
    toString() {
      return `${this.scheme}:${this.path}${this.query ? `?${this.query}` : ''}`;
    }
  }

  class Position {
    constructor(line, character) {
      this.line = line;
      this.character = character;
    }
  }

  class Range {
    constructor(startLine, startChar, endLine, endChar) {
      if (startLine instanceof Position) {
        this.start = startLine;
        this.end = startChar;
      } else {
        this.start = new Position(startLine, startChar);
        this.end = new Position(endLine, endChar);
      }
    }
  }

  class TreeItem {
    constructor(label, collapsibleState) {
      this.label = label;
      this.collapsibleState = collapsibleState;
    }
  }

  class EventEmitter {
    constructor() {
      this.listeners = [];
      this.events = [];
      this.disposed = false;
      this.event = listener => {
        this.listeners.push(listener);
        return { dispose: () => { this.listeners = this.listeners.filter(fn => fn !== listener); } };
      };
    }
    fire(data) {
      this.events.push(data);
      for (const listener of [...this.listeners]) listener(data);
    }
    dispose() {
      this.disposed = true;
      this.listeners = [];
    }
  }

  class DocumentLink {
    constructor(range, target) {
      this.range = range;
      this.target = target;
    }
  }

  class DocumentDropOrPasteEditKind {
    constructor(value) {
      this.value = value;
    }
    append(...parts) {
      return new DocumentDropOrPasteEditKind([this.value, ...parts].filter(Boolean).join('.'));
    }
  }
  DocumentDropOrPasteEditKind.Empty = new DocumentDropOrPasteEditKind('');

  class DocumentPasteEdit {
    constructor(insertText, title, kind) {
      this.insertText = insertText;
      this.title = title;
      this.kind = kind;
    }
  }

  class RelativePattern {
    constructor(base, pattern) {
      this.base = base;
      this.pattern = pattern;
    }
  }

  const vscode = {
    Uri,
    Position,
    Range,
    TreeItem,
    TreeItemCollapsibleState: { None: 0, Collapsed: 1, Expanded: 2 },
    EventEmitter,
    DocumentLink,
    DocumentDropOrPasteEditKind,
    DocumentPasteEdit,
    RelativePattern,
    ViewColumn: { One: 1, Two: 2, Beside: -2 },
    TextEditorRevealType: { InCenter: 2 },
    env: {
      language,
      openExternal: async uri => { state.externalUrls.push(uri); return true; },
    },
    window: {
      get activeTextEditor() { return state.activeTextEditor; },
      registerTreeDataProvider(id, provider) {
        state.treeProviders.set(id, provider);
        return { dispose() {} };
      },
      async showTextDocument(uri, options = {}) {
        const editor = {
          document: { uri },
          options,
          revealRange(range, revealType) {
            state.revealedRanges.push({ uri, range, revealType });
          },
        };
        state.shownDocs.push({ uri, options });
        return editor;
      },
      async showQuickPick(items) {
        if (state.quickPickQueue.length) {
          const pick = state.quickPickQueue.shift();
          return typeof pick === 'function' ? pick(items) : pick;
        }
        return items[0];
      },
      showInformationMessage(msg) { state.infoMessages.push(msg); },
      showErrorMessage(msg) { state.errorMessages.push(msg); },
    },
    workspace: {
      get textDocuments() { return state.textDocuments; },
      getConfiguration(section) {
        assert.equal(section, 'inbox');
        return {
          get(key, fallback) {
            if (key === 'workspaceRoots') return state.roots;
            if (key === 'language') return state.configLanguage;
            if (key === 'longTextThreshold') return state.threshold;
            return fallback;
          },
        };
      },
      registerTextDocumentContentProvider(scheme, provider) {
        state.contentProviders.set(scheme, provider);
        return { dispose() {} };
      },
      onDidOpenTextDocument(listener) {
        state.openDocListeners.push(listener);
        return { dispose() {} };
      },
      onDidSaveTextDocument(listener) {
        state.saveDocListeners.push(listener);
        return { dispose() {} };
      },
      onDidChangeConfiguration(listener) {
        state.configListeners.push(listener);
        return { dispose() {} };
      },
      createFileSystemWatcher(pattern) {
        const created = new EventEmitter();
        const changed = new EventEmitter();
        const deleted = new EventEmitter();
        const watcher = {
          pattern,
          onDidCreate: created.event,
          onDidChange: changed.event,
          onDidDelete: deleted.event,
          fireCreate: uri => created.fire(uri),
          fireChange: uri => changed.fire(uri),
          fireDelete: uri => deleted.fire(uri),
          dispose() { created.dispose(); changed.dispose(); deleted.dispose(); },
        };
        state.watchers.push(watcher);
        return watcher;
      },
    },
    languages: {
      registerDocumentLinkProvider(selector, provider) {
        state.linkProviders.push({ selector, provider });
        return { dispose() {} };
      },
      registerDocumentPasteEditProvider(selector, provider, metadata) {
        state.pasteProviders.push({ selector, provider, metadata });
        return { dispose() {} };
      },
    },
    commands: {
      registerCommand(id, handler) {
        state.commands.set(id, handler);
        return { dispose() {} };
      },
    },
  };

  return { vscode, state };
}

function makeTextDocument(vscode, filePath, text) {
  return {
    uri: vscode.Uri.file(filePath),
    getText() { return text; },
    positionAt(offset) {
      const before = text.slice(0, offset);
      const lines = before.split('\n');
      return new vscode.Position(lines.length - 1, lines[lines.length - 1].length);
    },
  };
}

function makeDataTransfer(entries) {
  const map = new Map(Object.entries(entries));
  return {
    get(mime) {
      return map.get(mime);
    },
  };
}

function createWorkspaceFixture(t) {
  const base = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-vscode-oss-')));
  t.after(() => fs.rmSync(base, { recursive: true, force: true }));
  const home = path.join(base, 'home');
  const workspace = path.join(base, 'workspace');
  const taskA = path.join(workspace, 'tasks', 'alpha');
  const taskB = path.join(workspace, 'tasks', 'beta');
  fs.mkdirSync(path.join(taskA, '.run'), { recursive: true });
  fs.mkdirSync(path.join(taskA, 'attachments'), { recursive: true });
  fs.mkdirSync(path.join(taskB, '.run'), { recursive: true });
  fs.mkdirSync(path.join(workspace, 'settings'), { recursive: true });
  fs.writeFileSync(path.join(workspace, 'settings', 'config.json'), '{}');
  fs.writeFileSync(path.join(workspace, 'new.md'), '# New request\n');

  fs.writeFileSync(path.join(taskA, '.run', 'session.json'), JSON.stringify({ title: 'Alpha Task' }));
  fs.writeFileSync(
    path.join(taskA, 'receipt.md'),
    '---\nstatus: needs-you\n---\n\n# Alpha\n\n## Your reply\n\n',
  );
  fs.writeFileSync(path.join(taskA, 'attachments', 'notes.md'), 'line 1\nline 2\nline 3\n');

  fs.writeFileSync(path.join(taskB, '.run', 'session.json'), JSON.stringify({ title: 'Beta Task' }));
  fs.writeFileSync(
    path.join(taskB, 'receipt.md'),
    '---\nstatus: running\n---\n\n# Beta\n\n## Your reply\n\n',
  );
  fs.writeFileSync(path.join(taskB, '.run', 'progress.log'), 'step 1\nstep 2\n');

  return {
    base,
    home,
    workspace,
    newMd: path.join(workspace, 'new.md'),
    receiptA: path.join(taskA, 'receipt.md'),
    receiptB: path.join(taskB, 'receipt.md'),
    notesA: path.join(taskA, 'attachments', 'notes.md'),
    progressB: path.join(taskB, '.run', 'progress.log'),
  };
}

test('package manifest defines inbox-dev.inbox extension and complete bilingual NLS', () => {
  const pkg = JSON.parse(fs.readFileSync(path.join(__dirname, 'package.json'), 'utf8'));
  const nlsEn = JSON.parse(fs.readFileSync(path.join(__dirname, 'package.nls.json'), 'utf8'));
  const nlsZh = JSON.parse(fs.readFileSync(path.join(__dirname, 'package.nls.zh-cn.json'), 'utf8'));

  assert.equal(pkg.name, 'inbox');
  assert.equal(pkg.publisher, 'inbox-dev');
  assert.equal(pkg.engines.vscode, '^1.90.0');
  assert.ok(pkg.contributes.commands.every(cmd => cmd.command.startsWith('inbox.')));

  const tokens = [...JSON.stringify(pkg).matchAll(/%([a-zA-Z0-9._-]+)%/g)].map(match => match[1]);
  assert.ok(tokens.length > 0);
  for (const token of tokens) {
    assert.ok(nlsEn[token], `Missing en NLS token: ${token}`);
    assert.ok(nlsZh[token], `Missing zh-cn NLS token: ${token}`);
  }
});

test('DocumentLinkProvider and openLinkBeside open artifacts in ViewColumn.Two with preserveFocus and line reveal', async t => {
  const fx = createWorkspaceFixture(t);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en' });
  const context = { subscriptions: [] };
  const { store } = activate(context, vscode, { home: fx.home });

  assert.equal(state.linkProviders.length, 1);
  assert.equal(state.linkProviders[0].selector, 'markdown');
  const provider = state.linkProviders[0].provider;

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

  assert.equal(links.length, 2);
  // Ensure the range points to the destination inside (...), not the identical label inside [...]
  assert.equal(links[0].range.start.line, 0);
  assert.equal(links[0].range.start.character, '[attachments/notes.md]('.length);
  assert.equal(links[0].tooltip, 'Open link beside receipt');

  const outsideDoc = makeTextDocument(vscode, path.join(fx.base, 'outside.md'), '[a](attachments/notes.md)');
  assert.deepEqual(provider.provideDocumentLinks(outsideDoc), []);

  const queryArgs = JSON.parse(decodeURIComponent(links[1].target.query));
  await state.commands.get('inbox.openLinkBeside')(queryArgs[0]);

  assert.equal(state.shownDocs.length, 1);
  assert.equal(state.shownDocs[0].uri.fsPath, fx.notesA);
  assert.equal(state.shownDocs[0].options.viewColumn, vscode.ViewColumn.Two);
  assert.equal(state.shownDocs[0].options.preserveFocus, true);
  assert.equal(state.shownDocs[0].options.preview, true);
  assert.equal(state.shownDocs[0].options.selection.start.line, 1);
  assert.equal(state.shownDocs[0].options.selection.end.line, 2);
  assert.equal(state.revealedRanges.length, 1);
  assert.equal(state.revealedRanges[0].revealType, vscode.TextEditorRevealType.InCenter);

  await openLinkBeside(vscode, store, { href: `${fileUri}:3:4`, source: fx.receiptA });
  assert.equal(state.shownDocs[1].options.selection.start.line, 2);
  assert.equal(state.shownDocs[1].options.selection.start.character, 3);

  await openLinkBeside(vscode, store, { href: 'https://example.com/path', source: fx.receiptA });
  assert.equal(state.externalUrls.length, 1);
});

test('DocumentPasteEditProvider handles images, text/uri-list files, long text, and leaves short text untouched', async t => {
  const fx = createWorkspaceFixture(t);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en', threshold: 100 });
  const context = { subscriptions: [] };
  activate(context, vscode, { home: fx.home });

  assert.equal(state.pasteProviders.length, 1);
  const { selector, provider, metadata } = state.pasteProviders[0];
  assert.equal(selector, 'markdown');
  assert.equal(metadata.providedPasteEditKinds.length, 1);
  assert.ok(metadata.pasteMimeTypes.includes('image/png'));
  assert.ok(metadata.pasteMimeTypes.includes('text/uri-list'));
  assert.ok(metadata.pasteMimeTypes.includes('text/plain'));

  const receiptDoc = makeTextDocument(vscode, fx.receiptA, fs.readFileSync(fx.receiptA, 'utf8'));
  const newDoc = makeTextDocument(vscode, fx.newMd, fs.readFileSync(fx.newMd, 'utf8'));

  // 1. Image paste into receipt -> attachments/
  const imgEdits = await provider.provideDocumentPasteEdits(receiptDoc, [], makeDataTransfer({
    'image/png': { asFile: () => ({ name: 'shot.png', data: async () => Uint8Array.from([1, 2, 3, 4]) }) },
  }));
  assert.equal(imgEdits.length, 1);
  const resolvedImg = provider.resolveDocumentPasteEdit(imgEdits[0]);
  assert.match(resolvedImg.insertText, /^!\[shot\.png\]\(attachments\/[0-9a-f-]+-shot\.png\)$/);
  assert.equal(resolvedImg.insertText.includes('vscode://'), false);

  // 2. Image paste into new.md -> inbox/.attachments/
  const newImgEdits = await provider.provideDocumentPasteEdits(newDoc, [], makeDataTransfer({
    'image/png': { asFile: () => ({ name: 'intake.png', data: async () => Uint8Array.from([5, 6]) }) },
  }));
  assert.equal(newImgEdits.length, 1);
  const resolvedNewImg = provider.resolveDocumentPasteEdit(newImgEdits[0]);
  assert.match(resolvedNewImg.insertText, /^!\[intake\.png\]\(inbox\/\.attachments\/[0-9a-f-]+-intake\.png\)$/);

  // 3. text/uri-list file paste -> attachments/
  const sampleFile = path.join(fx.base, 'spec.pdf');
  fs.writeFileSync(sampleFile, 'PDF-DATA');
  const uriEdits = await provider.provideDocumentPasteEdits(receiptDoc, [], makeDataTransfer({
    'text/uri-list': { asString: async () => `# comment\n${pathToFileURL(sampleFile).href}\nhttps://example.com/ignored\n` },
    'image/png': { asFile: () => ({ name: 'icon.png', data: async () => Uint8Array.from([9]) }) },
  }));
  assert.equal(uriEdits.length, 1);
  const resolvedUri = provider.resolveDocumentPasteEdit(uriEdits[0]);
  assert.match(resolvedUri.insertText, /^\[spec\.pdf\]\(attachments\/[0-9a-f-]+-spec\.pdf\)$/);

  // 4. Long plain text (> 100 chars) -> attachments/pasted-text.txt
  const longText = 'x'.repeat(101);
  const longEdits = await provider.provideDocumentPasteEdits(receiptDoc, [], makeDataTransfer({
    'text/plain': { asString: async () => longText },
  }));
  assert.equal(longEdits.length, 1);
  const resolvedLong = provider.resolveDocumentPasteEdit(longEdits[0]);
  assert.match(resolvedLong.insertText, /^\[pasted-text\.txt\]\(attachments\/[0-9a-f-]+-pasted-text\.txt\)$/);

  // 5. Short plain text (<= 100 chars) -> undefined (falls through untouched)
  const shortEdits = await provider.provideDocumentPasteEdits(receiptDoc, [], makeDataTransfer({
    'text/plain': { asString: async () => 'x'.repeat(100) },
  }));
  assert.equal(shortEdits, undefined);

  // 6. Document outside workspace -> undefined
  const outsideDoc = makeTextDocument(vscode, path.join(fx.base, 'random.md'), 'hello');
  const outsideEdits = await provider.provideDocumentPasteEdits(outsideDoc, [], makeDataTransfer({
    'text/plain': { asString: async () => longText },
  }));
  assert.equal(outsideEdits, undefined);
});

test('sidebar task tree renders localized status groups, task commands, and refreshes', async t => {
  const fx = createWorkspaceFixture(t);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  const context = { subscriptions: [] };
  activate(context, vscode, { home: fx.home });

  const tree = state.treeProviders.get('inbox.tasks');
  assert.ok(tree);
  const groups = tree.getChildren();
  assert.equal(groups.length, 6);
  const needsYou = groups.find(item => item.status === 'needs-you');
  assert.equal(needsYou.label, '待处理');
  assert.equal(needsYou.description, '1');
  assert.equal(needsYou.collapsibleState, vscode.TreeItemCollapsibleState.Expanded);
  const later = groups.find(item => item.status === 'later');
  assert.equal(later.collapsibleState, vscode.TreeItemCollapsibleState.Collapsed);

  const tasks = tree.getChildren(needsYou);
  assert.equal(tasks.length, 1);
  assert.equal(tasks[0].label, 'Alpha Task');
  assert.equal(tasks[0].contextValue, 'inbox-task-needs-you');
  assert.equal(tasks[0].command.command, 'inbox.openReceipt');
  assert.equal(tasks[0].command.title, '打开回执');

  // Opening a receipt prefers its named status view symlink and relative links still resolve.
  const viewDir = path.join(fx.workspace, '0-needs-you');
  fs.mkdirSync(viewDir, { recursive: true });
  const viewLink = path.join(viewDir, 'Alpha Task.md');
  fs.symlinkSync(path.relative(viewDir, fx.receiptA), viewLink);
  await state.commands.get('inbox.openReceipt')(fx.receiptA);
  assert.equal(state.shownDocs.at(-1).uri.fsPath, viewLink);
  await openLinkBeside(vscode, { getTask: p => p === fx.receiptA ? { receipt: fx.receiptA } : undefined, workspaceFor: () => ({ root: fx.workspace }) }, { href: 'attachments/notes.md', source: viewLink });
  assert.equal(state.shownDocs.at(-1).uri.fsPath, fx.notesA);
  await openLinkBeside(vscode, { getTask: p => p === fx.receiptA ? { receipt: fx.receiptA } : undefined, workspaceFor: () => ({ root: fx.workspace }) }, { href: '/tasks/alpha/attachments/notes.md', source: viewLink });
  assert.equal(state.shownDocs.at(-1).uri.fsPath, fx.notesA);

  const running = groups.find(item => item.status === 'running');
  assert.equal(running.description, '1');
  assert.equal(tree.getChildren(running)[0].contextValue, 'inbox-task-running');

  let changed = 0;
  tree.onDidChangeTreeData(() => { changed++; });
  state.commands.get('inbox.refresh')();
  assert.equal(changed, 1);
});

test('save-triggered reply queueing atomically queues new replies once and supports commands', async t => {
  const fx = createWorkspaceFixture(t);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en' });
  const context = { subscriptions: [] };
  activate(context, vscode, { home: fx.home });

  const replyDir = path.join(path.dirname(fx.receiptA), '.run', 'reply-inbox');
  const initialDoc = makeTextDocument(vscode, fx.receiptA, '---\nstatus: needs-you\n---\n\n## Your reply\n\nExisting\n');
  for (const fn of state.openDocListeners) fn(initialDoc);
  for (const fn of state.saveDocListeners) fn(initialDoc);
  assert.equal(fs.existsSync(replyDir), false);

  const updatedDoc = makeTextDocument(vscode, fx.receiptA, '---\nstatus: needs-you\n---\n\n## Your reply\n\nShip it now\n');
  for (const fn of state.saveDocListeners) fn(updatedDoc);
  const queued = fs.readdirSync(replyDir);
  assert.equal(queued.length, 1);
  assert.equal(fs.readFileSync(path.join(replyDir, queued[0]), 'utf8'), 'Ship it now');

  // Re-saving unchanged answer does not re-queue or error
  for (const fn of state.saveDocListeners) fn(updatedDoc);
  assert.equal(fs.readdirSync(replyDir).length, 1);

  // Explicit status command queues action
  await state.commands.get('inbox.setStatus')(fx.receiptA, 'later');
  assert.equal(fs.readdirSync(replyDir).length, 2);

  // Explicit submitReply command uses active editor text and shows notification
  state.activeTextEditor = {
    document: makeTextDocument(vscode, fx.receiptA, '---\nstatus: needs-you\n---\n\n## Your reply\n\nManual submit\n'),
  };
  await state.commands.get('inbox.submitReply')(fx.receiptA);
  assert.equal(fs.readdirSync(replyDir).length, 3);
  assert.ok(state.infoMessages.includes('Reply queued'));
  assert.deepEqual(state.errorMessages, []);
});

test('inbox-progress virtual document provider serves live tail and refreshes on watcher events', async t => {
  const fx = createWorkspaceFixture(t);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'en' });
  const context = { subscriptions: [] };
  activate(context, vscode, { home: fx.home });

  const provider = state.contentProviders.get('inbox-progress');
  assert.ok(provider);

  await state.commands.get('inbox.openProgress')(fx.receiptB);
  assert.equal(state.shownDocs.length, 1);
  assert.equal(state.shownDocs[0].uri.scheme, 'inbox-progress');
  assert.equal(state.shownDocs[0].uri.path, fx.progressB);

  const uri = progressUri(vscode, fx.progressB);
  assert.equal(provider.provideTextDocumentContent(uri), 'step 1\nstep 2\n');

  const changedUris = [];
  provider.onDidChange(changed => changedUris.push(changed));

  fs.appendFileSync(fx.progressB, 'step 3\n');
  const progressWatcher = state.watchers.find(w => w.pattern.pattern === 'tasks/*/.run/progress.log');
  assert.ok(progressWatcher);
  progressWatcher.fireChange(vscode.Uri.file(fx.progressB));

  assert.equal(changedUris.length, 1);
  assert.equal(changedUris[0].scheme, 'inbox-progress');
  assert.equal(changedUris[0].path, fx.progressB);
  assert.equal(provider.provideTextDocumentContent(uri), 'step 1\nstep 2\nstep 3\n');
});

test('symlinked view saves queue replies, session.json refreshes titles, and vscode://file links open beside', async t => {
  const fx = createWorkspaceFixture(t);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  const context = { subscriptions: [] };
  activate(context, vscode, { home: fx.home });

  // Newly created task after activation, accessed via named view symlink done/fresh-title.md
  const freshDir = path.join(fx.workspace, 'tasks', 'pending-fresh01');
  fs.mkdirSync(path.join(freshDir, '.run'), { recursive: true });
  const freshReceipt = path.join(freshDir, 'receipt.md');
  fs.writeFileSync(freshReceipt, '---\nstatus: review\n---\n\n## 你的答复\n');
  fs.writeFileSync(path.join(freshDir, '.run', 'session.json'), JSON.stringify({ title: 'fresh-title' }));
  fs.mkdirSync(path.join(fx.workspace, 'done'), { recursive: true });
  const viewLink = path.join(fx.workspace, 'done', 'fresh-title.md');
  fs.symlinkSync(path.join('..', 'tasks', 'pending-fresh01', 'receipt.md'), viewLink);

  const savedDoc = makeTextDocument(vscode, viewLink, '---\nstatus: review\n---\n\n## 你的答复\n\nFollow up\n');
  for (const fn of state.saveDocListeners) fn(savedDoc);
  const replyDir = path.join(freshDir, '.run', 'reply-inbox');
  const queued = fs.readdirSync(replyDir);
  assert.equal(queued.length, 1);
  assert.equal(fs.readFileSync(path.join(replyDir, queued[0]), 'utf8'), 'Follow up');

  // Session watcher pattern covers session.json updates
  const taskWatcher = state.watchers.find(w => w.pattern.pattern === 'tasks/*/{receipt.md,.run/session.json}');
  assert.ok(taskWatcher);

  // vscode://file link opens beside in column two
  const provider = state.linkProviders[0].provider;
  const linkDoc = makeTextDocument(vscode, fx.receiptA, `[note](vscode://file${fx.notesA}#L2)\n`);
  const links = provider.provideDocumentLinks(linkDoc);
  assert.equal(links.length, 1);
  const args = JSON.parse(decodeURIComponent(links[0].target.query));
  await state.commands.get('inbox.openLinkBeside')(args[0]);
  assert.equal(state.shownDocs.length, 1);
  assert.equal(state.shownDocs[0].uri.fsPath, fs.realpathSync(fx.notesA));
  assert.equal(state.shownDocs[0].options.viewColumn, vscode.ViewColumn.Two);
});

test('visual paste handles vscode.markdown.editor Cmd+V hook, Cmd+Option+V clipboard, and symlink-relative images', async t => {
  const { fileResourcesToMarkdownLinks } = require('./clipboard');
  const fx = createWorkspaceFixture(t);
  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn', threshold: 100 });

  const appliedEdits = [];
  const executedCommands = [];
  const openDocs = new Map();
  class WorkspaceEdit {
    constructor() { this.ops = []; }
    insert(uri, position, text) { this.ops.push({ type: 'insert', uri, position, text }); }
    replace(uri, range, text) { this.ops.push({ type: 'replace', uri, range, text }); }
  }
  class TabInputText {
    constructor(uri) { this.uri = uri; }
  }
  class TabInputCustom {
    constructor(uri, viewType) { this.uri = uri; this.viewType = viewType; }
  }
  vscode.WorkspaceEdit = WorkspaceEdit;
  vscode.TabInputText = TabInputText;
  vscode.TabInputCustom = TabInputCustom;
  vscode.workspace.openTextDocument = async uri => {
    if (!openDocs.has(uri.fsPath)) {
      const doc = makeTextDocument(vscode, uri.fsPath, fs.readFileSync(uri.fsPath, 'utf8'));
      doc.version = 1;
      openDocs.set(uri.fsPath, doc);
    }
    return openDocs.get(uri.fsPath);
  };
  vscode.workspace.applyEdit = async edit => {
    appliedEdits.push(edit);
    return true;
  };
  vscode.commands.executeCommand = async (cmd, ...args) => {
    executedCommands.push({ cmd, args });
    return true;
  };
  const activeTabGroup = { activeTab: undefined };
  vscode.window.tabGroups = { activeTabGroup };

  let nextClipboard = { kind: 'empty' };
  const context = { subscriptions: [] };
  activate(context, vscode, {
    home: fx.home,
    clipboard: {
      readClipboard: async dest => {
        if (nextClipboard.kind === 'image') fs.writeFileSync(dest, Buffer.from([137, 80, 78, 71]));
        return nextClipboard;
      },
    },
  });

  // 1. fileResourcesToMarkdownLinks encodes spaces and parentheses cleanly
  const sampleWithParens = path.join(fx.base, 'doc (1).md');
  const linked = fileResourcesToMarkdownLinks(pathToFileURL(sampleWithParens).href);
  const escapedLabel = sampleWithParens.replace(/([\\`*_[\]<>])/g, '\\$1');
  assert.equal(linked, `[${escapedLabel}](vscode://file${encodeURI(sampleWithParens).replace(/\(/g, '%28').replace(/\)/g, '%29')})`);

  // 2. Custom markdown editor on new.md: Cmd+V hook handles files, images, long text, and yields on short text
  activeTabGroup.activeTab = { input: new TabInputCustom(vscode.Uri.file(fx.newMd), 'vscode.markdown.editor') };
  const tryPaste = state.commands.get('box.tryPasteAttachments');
  assert.ok(tryPaste);

  nextClipboard = { kind: 'files', resources: pathToFileURL(fx.notesA).href };
  assert.equal(await tryPaste({ file: fx.newMd, version: 1 }), true);
  assert.match(appliedEdits.at(-1).ops[0].text, /vscode:\/\/file.*notes\.md/);

  nextClipboard = { kind: 'text', text: 'a'.repeat(101) };
  assert.equal(await tryPaste({ file: fx.newMd, version: 1 }), true);
  assert.match(appliedEdits.at(-1).ops[0].text, /\[pasted-text\.txt\]\(inbox\/\.attachments\/[0-9a-f-]+-pasted-text\.txt\)/);

  nextClipboard = { kind: 'text', text: 'short text' };
  assert.equal(await tryPaste({ file: fx.newMd, version: 1 }), false);

  // 3. Symlink view (0-needs-you/Alpha Task.md) writes image relative to the symlink so preview renders
  const viewDir = path.join(fx.workspace, '0-needs-you');
  fs.mkdirSync(viewDir, { recursive: true });
  const viewLink = path.join(viewDir, 'Alpha Task.md');
  fs.symlinkSync(path.relative(viewDir, fx.receiptA), viewLink);
  activeTabGroup.activeTab = { input: new TabInputCustom(vscode.Uri.file(viewLink), 'vscode.markdown.editor') };

  nextClipboard = { kind: 'image', format: 'png' };
  assert.equal(await tryPaste({ file: viewLink, version: 1 }), true);
  assert.match(appliedEdits.at(-1).ops[0].text, /!\[image\.png\]\(\.\.\/tasks\/alpha\/attachments\/[0-9a-f-]+-image\.png\)/);

  // 4. Native TextEditor Cmd+V (inbox.pasteVisual) inserts at cursor selection for long text, falls back for short text
  const doc = makeTextDocument(vscode, fx.receiptA, fs.readFileSync(fx.receiptA, 'utf8'));
  const selection = new vscode.Range(6, 0, 6, 0);
  activeTabGroup.activeTab = { input: new TabInputText(vscode.Uri.file(fx.receiptA)) };
  state.activeTextEditor = { document: doc, selection };

  nextClipboard = { kind: 'text', text: 'b'.repeat(120) };
  await state.commands.get('inbox.pasteVisual')();
  assert.equal(appliedEdits.at(-1).ops[0].type, 'replace');
  assert.match(appliedEdits.at(-1).ops[0].text, /^\[pasted-text\.txt\]\(attachments\/[0-9a-f-]+-pasted-text\.txt\)$/);

  nextClipboard = { kind: 'text', text: 'short' };
  await state.commands.get('inbox.pasteVisual')();
  assert.equal(executedCommands.at(-1).cmd, 'editor.action.clipboardPasteAction');
});

test('split layout keeps receipts in Column One and moves opened artifacts to Column Two', async t => {
  const { createSplitLayout } = require('./layout');
  const fx = createWorkspaceFixture(t);
  const { vscode } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  const core = require('../sdk');
  const store = new core.TaskStore([fx.workspace], fx.home);

  const commands = [];
  vscode.commands.executeCommand = async (cmd, ...args) => {
    commands.push({ cmd, args });
    return true;
  };

  const tabChanges = new vscode.EventEmitter();
  const groupChanges = new vscode.EventEmitter();
  const group1 = { viewColumn: vscode.ViewColumn.One, tabs: [], activeTab: undefined };
  const group2 = { viewColumn: vscode.ViewColumn.Two, tabs: [], activeTab: undefined };
  const tabGroups = {
    all: [group1],
    activeTabGroup: group1,
    onDidChangeTabs: tabChanges.event,
    onDidChangeTabGroups: groupChanges.event,
  };
  vscode.window.tabGroups = tabGroups;

  const receiptTab = { input: { uri: vscode.Uri.file(fx.receiptA) }, isPreview: true };
  group1.tabs = [receiptTab];
  group1.activeTab = receiptTab;

  const layout = createSplitLayout(vscode, store);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(commands.map(c => c.cmd), ['workbench.action.keepEditor']);
  receiptTab.isPreview = false;

  // 1. Artifact opened in Column One when only 1 group exists -> moveEditorToRightGroup + focusFirstEditorGroup
  commands.length = 0;
  const artifactTab1 = { input: { uri: vscode.Uri.file(fx.notesA) }, isPreview: false };
  group1.tabs = [receiptTab, artifactTab1];
  group1.activeTab = artifactTab1;
  await layout.handleChange({ opened: [artifactTab1], closed: [], changed: [] });
  assert.deepEqual(commands.map(c => c.cmd), [
    'workbench.action.moveEditorToRightGroup',
    'workbench.action.focusFirstEditorGroup',
  ]);

  // Simulate Group 2 now existing with artifactTab1, receipt active again in Group 1
  tabGroups.all = [group1, group2];
  group1.tabs = [receiptTab];
  group1.activeTab = receiptTab;
  group2.tabs = [artifactTab1];
  group2.activeTab = artifactTab1;
  tabGroups.activeTabGroup = group1;

  // 2. Second artifact opened in Column One (even when opened and activated across two events) -> moveActiveEditor to Group 2
  commands.length = 0;
  const externalFile = path.join(fx.base, 'code.go');
  fs.writeFileSync(externalFile, 'package main\n');
  const artifactTab2 = { input: { uri: vscode.Uri.file(externalFile) }, isPreview: false };
  group1.tabs = [receiptTab, artifactTab2];
  // First event: opened while receipt is still active
  await layout.handleChange({ opened: [artifactTab2], closed: [], changed: [] });
  assert.deepEqual(commands, []);
  // Second event: artifactTab2 becomes active
  group1.activeTab = artifactTab2;
  await layout.handleChange({ opened: [], closed: [], changed: [artifactTab2] });
  assert.equal(commands.length, 2);
  assert.equal(commands[0].cmd, 'moveActiveEditor');
  assert.deepEqual(commands[0].args[0], { to: 'position', by: 'group', value: vscode.ViewColumn.Two });
  assert.equal(commands[1].cmd, 'workbench.action.focusFirstEditorGroup');

  // 3. Receipt opened in Column Two -> moved back to Column One
  commands.length = 0;
  const receiptBTab = { input: { uri: vscode.Uri.file(fx.receiptB) }, isPreview: false };
  group2.tabs = [artifactTab1, receiptBTab];
  group2.activeTab = receiptBTab;
  tabGroups.activeTabGroup = group2;
  await layout.handleChange({ opened: [receiptBTab], closed: [], changed: [] });
  assert.equal(commands.length, 1);
  assert.equal(commands[0].cmd, 'moveActiveEditor');
  assert.deepEqual(commands[0].args[0], { to: 'position', by: 'group', value: vscode.ViewColumn.One });

  // 4. Manual drag of artifact from Group 2 to Group 1 (same URI in closed & opened) -> untouched
  commands.length = 0;
  const draggedTab = { input: { uri: vscode.Uri.file(fx.notesA) }, isPreview: false };
  group1.tabs = [receiptTab, draggedTab];
  group1.activeTab = draggedTab;
  tabGroups.activeTabGroup = group1;
  await layout.handleChange({ opened: [draggedTab], closed: [artifactTab1], changed: [] });
  assert.deepEqual(commands, []);

  // 5. Clicking a non-receipt tab inside Group 2 -> untouched
  commands.length = 0;
  group2.tabs = [artifactTab2];
  group2.activeTab = artifactTab2;
  tabGroups.activeTabGroup = group2;
  await layout.handleChange({ opened: [], closed: [], changed: [artifactTab2] });
  assert.deepEqual(commands, []);

  layout.dispose();
});
