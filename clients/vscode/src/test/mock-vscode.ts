import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { expect } from 'vitest';
import type {
  VsCodeApi,
  VsDataTransfer,
  VsDataTransferItem,
  VsTextDocument,
  VsUri,
} from '../vscode-types.ts';

export function createMockVscode({
  roots = [] as string[],
  language = 'en',
  configLanguage = 'auto',
  threshold = 100,
  externalOpenMode = 'open',
  externalOpenExtensions = undefined as string[] | undefined,
  splitSyncMode = 'task-scoped',
  autoAdvanceAfterAction = true,
} = {}) {
  const state = {
    roots: [...roots],
    configLanguage,
    threshold,
    externalOpenMode,
    externalOpenExtensions,
    splitSyncMode,
    autoAdvanceAfterAction,
    treeProviders: new Map<string, any>(),
    linkProviders: [] as Array<{ selector: string; provider: any }>,
    pasteProviders: [] as Array<{ selector: string; provider: any; metadata: any }>,
    contentProviders: new Map<string, any>(),
    commands: new Map<string, (...args: any[]) => any>(),
    openDocListeners: [] as Array<(doc: VsTextDocument) => unknown>,
    saveDocListeners: [] as Array<(doc: VsTextDocument) => unknown>,
    changeDocListeners: [] as Array<(ev: { document: VsTextDocument }) => unknown>,
    configListeners: [] as Array<(ev: unknown) => unknown>,
    watchers: [] as any[],
    shownDocs: [] as Array<{ uri: VsUri; options: Record<string, any> }>,
    revealedRanges: [] as Array<{ uri: VsUri; range: any; revealType?: number }>,
    externalUrls: [] as VsUri[],
    clipboardWrites: [] as string[],
    infoMessages: [] as string[],
    infoNotices: [] as Array<{ message: string; items: string[] }>,
    infoChoiceQueue: [] as Array<string | undefined | ((items: string[]) => string | undefined)>,
    warningNotices: [] as Array<{ message: string; modal: boolean; items: string[] }>,
    warningChoiceQueue: [] as Array<string | undefined | ((items: string[]) => string | undefined)>,
    errorMessages: [] as string[],
    quickPickQueue: [] as any[],
    statusBarItems: [] as any[],
    fileDecorationProviders: [] as any[],
    activeTextEditor: undefined as any,
    textDocuments: [] as VsTextDocument[],
  };

  class Uri implements VsUri {
    scheme: string;
    path: string;
    query: string;
    fsPath: string;
    constructor({
      scheme,
      path: uriPath,
      query = '',
      fsPath,
    }: { scheme: string; path: string; query?: string; fsPath?: string }) {
      this.scheme = scheme;
      this.path = uriPath;
      this.query = query;
      this.fsPath = fsPath ?? uriPath;
    }
    static file(filePath: string) {
      return new Uri({ scheme: 'file', path: filePath, fsPath: filePath });
    }
    static from(parts: { scheme: string; path?: string; query?: string }) {
      return new Uri({
        scheme: parts.scheme,
        path: parts.path || '',
        query: parts.query || '',
        fsPath: parts.path || '',
      });
    }
    static parse(raw: string) {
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
    line: number;
    character: number;
    constructor(line: number, character: number) {
      this.line = line;
      this.character = character;
    }
  }

  class Range {
    start: Position;
    end: Position;
    constructor(
      startLine: number | Position,
      startChar: number | Position,
      endLine?: number,
      endChar?: number,
    ) {
      if (startLine instanceof Position && startChar instanceof Position) {
        this.start = startLine;
        this.end = startChar;
      } else {
        this.start = new Position(startLine as number, startChar as number);
        this.end = new Position(endLine ?? 0, endChar ?? 0);
      }
    }
  }

  class TreeItem {
    label: string;
    collapsibleState?: number;
    constructor(label: string, collapsibleState?: number) {
      this.label = label;
      this.collapsibleState = collapsibleState;
    }
  }

  class EventEmitter<T = void> {
    listeners: Array<(data: T) => unknown> = [];
    events: T[] = [];
    disposed = false;
    event = (listener: (data: T) => unknown) => {
      this.listeners.push(listener);
      return {
        dispose: () => {
          this.listeners = this.listeners.filter((fn) => fn !== listener);
        },
      };
    };
    fire(data?: T) {
      this.events.push(data as T);
      for (const listener of [...this.listeners]) listener(data as T);
    }
    dispose() {
      this.disposed = true;
      this.listeners = [];
    }
  }

  class DocumentLink {
    range: Range;
    target?: VsUri;
    tooltip?: string;
    constructor(range: Range, target?: VsUri) {
      this.range = range;
      this.target = target;
    }
  }

  class DocumentDropOrPasteEditKind {
    static Empty = new DocumentDropOrPasteEditKind('');
    value: string;
    constructor(value: string) {
      this.value = value;
    }
    append(...parts: string[]) {
      return new DocumentDropOrPasteEditKind([this.value, ...parts].filter(Boolean).join('.'));
    }
  }

  class DocumentPasteEdit {
    insertText: string;
    title: string;
    kind: DocumentDropOrPasteEditKind;
    constructor(insertText: string, title: string, kind: DocumentDropOrPasteEditKind) {
      this.insertText = insertText;
      this.title = title;
      this.kind = kind;
    }
  }

  class RelativePattern {
    base: string;
    pattern: string;
    constructor(base: string, pattern: string) {
      this.base = base;
      this.pattern = pattern;
    }
  }

  class WorkspaceEdit {
    ops: Array<{ type: string; uri: VsUri; position?: unknown; range?: unknown; text: string }> = [];
    insert(uri: VsUri, position: unknown, text: string) {
      this.ops.push({ type: 'insert', uri, position, text });
    }
    replace(uri: VsUri, range: unknown, text: string) {
      this.ops.push({ type: 'replace', uri, range, text });
    }
  }

  class ThemeColor {
    readonly id: string;
    constructor(id: string) {
      this.id = id;
    }
  }

  const vscode: VsCodeApi & Record<string, any> = {
    Uri,
    Position,
    Range: Range as any,
    TreeItem,
    TreeItemCollapsibleState: { None: 0, Collapsed: 1, Expanded: 2 },
    EventEmitter: EventEmitter as any,
    DocumentLink,
    DocumentDropOrPasteEditKind,
    DocumentPasteEdit,
    WorkspaceEdit: WorkspaceEdit as any,
    ThemeColor,
    StatusBarAlignment: { Left: 1, Right: 2 },
    QuickPickItemKind: { Separator: -1, Default: 0 },
    RelativePattern,
    ViewColumn: { One: 1, Two: 2, Beside: -2 },
    TextEditorRevealType: { InCenter: 2 },
    env: {
      language,
      openExternal: async (uri: VsUri) => {
        state.externalUrls.push(uri);
        return true;
      },
      clipboard: {
        async writeText(value: string) {
          state.clipboardWrites.push(value);
        },
      },
    },
    window: {
      get activeTextEditor() {
        return state.activeTextEditor;
      },
      registerTreeDataProvider(id: string, provider: unknown) {
        state.treeProviders.set(id, provider);
        return { dispose() {} };
      },
      async showTextDocument(uri: VsUri, options: Record<string, unknown> = {}) {
        const editor = {
          document: { uri, getText: () => '', positionAt: () => new Position(0, 0) },
          options,
          revealRange(range: Range, revealType?: number) {
            state.revealedRanges.push({ uri, range, revealType });
          },
        };
        state.shownDocs.push({ uri, options });
        return editor;
      },
      async showQuickPick(items: any[]) {
        if (state.quickPickQueue.length) {
          const pick = state.quickPickQueue.shift();
          return typeof pick === 'function' ? pick(items) : pick;
        }
        return items[0];
      },
      createStatusBarItem(alignment?: number, priority?: number) {
        const item: any = {
          alignment,
          priority,
          text: '',
          tooltip: undefined,
          command: undefined,
          backgroundColor: undefined,
          visible: false,
          disposed: false,
          show() {
            this.visible = true;
          },
          hide() {
            this.visible = false;
          },
          dispose() {
            this.disposed = true;
          },
        };
        state.statusBarItems.push(item);
        return item;
      },
      registerFileDecorationProvider(provider: any) {
        state.fileDecorationProviders.push(provider);
        return { dispose() {} };
      },
      async showInformationMessage(msg: string, ...items: string[]) {
        state.infoMessages.push(msg);
        state.infoNotices.push({ message: msg, items });
        if (state.infoChoiceQueue.length) {
          const next = state.infoChoiceQueue.shift();
          return typeof next === 'function' ? next(items) : next;
        }
        return undefined;
      },
      async showWarningMessage(msg: string, optionsOrItem?: any, ...rest: string[]) {
        const isOptions = Boolean(optionsOrItem && typeof optionsOrItem === 'object');
        const modal = Boolean(isOptions && optionsOrItem.modal);
        const items = isOptions ? rest : typeof optionsOrItem === 'string' ? [optionsOrItem, ...rest] : rest;
        state.warningNotices.push({ message: msg, modal, items });
        if (state.warningChoiceQueue.length) {
          const next = state.warningChoiceQueue.shift();
          return typeof next === 'function' ? next(items) : next;
        }
        return undefined;
      },
      showErrorMessage(msg: string) {
        state.errorMessages.push(msg);
      },
    },
    workspace: {
      get textDocuments() {
        return state.textDocuments;
      },
      getConfiguration(section: string) {
        expect(section).toBe('inbox');
        return {
          get<T>(key: string, fallback: T): T {
            if (key === 'workspaceRoots') return state.roots as T;
            if (key === 'language') return state.configLanguage as T;
            if (key === 'longTextThreshold') return state.threshold as T;
            if (key === 'externalOpenMode') return state.externalOpenMode as T;
            if (key === 'externalOpenExtensions' && state.externalOpenExtensions !== undefined) {
              return state.externalOpenExtensions as T;
            }
            if (key === 'splitSyncMode') return state.splitSyncMode as T;
            if (key === 'autoAdvanceAfterAction') return state.autoAdvanceAfterAction as T;
            return fallback;
          },
        };
      },
      registerTextDocumentContentProvider(scheme: string, provider: unknown) {
        state.contentProviders.set(scheme, provider);
        return { dispose() {} };
      },
      onDidOpenTextDocument(listener: (doc: VsTextDocument) => unknown) {
        state.openDocListeners.push(listener);
        return { dispose() {} };
      },
      onDidSaveTextDocument(listener: (doc: VsTextDocument) => unknown) {
        state.saveDocListeners.push(listener);
        return { dispose() {} };
      },
      onDidChangeTextDocument(listener: (ev: { document: VsTextDocument }) => unknown) {
        state.changeDocListeners.push(listener);
        return { dispose() {} };
      },
      onDidChangeConfiguration(listener: (ev: any) => unknown) {
        state.configListeners.push(listener);
        return { dispose() {} };
      },
      createFileSystemWatcher(pattern: unknown) {
        const created = new EventEmitter<VsUri>();
        const changed = new EventEmitter<VsUri>();
        const deleted = new EventEmitter<VsUri>();
        const watcher = {
          pattern,
          onDidCreate: created.event,
          onDidChange: changed.event,
          onDidDelete: deleted.event,
          fireCreate: (uri: VsUri) => created.fire(uri),
          fireChange: (uri: VsUri) => changed.fire(uri),
          fireDelete: (uri: VsUri) => deleted.fire(uri),
          dispose() {
            created.dispose();
            changed.dispose();
            deleted.dispose();
          },
        };
        state.watchers.push(watcher);
        return watcher;
      },
      async openTextDocument(uri: VsUri) {
        return makeTextDocument(vscode, uri.fsPath, fs.readFileSync(uri.fsPath, 'utf8'));
      },
      async applyEdit() {
        return true;
      },
    },
    languages: {
      registerDocumentLinkProvider(selector: string, provider: unknown) {
        state.linkProviders.push({ selector, provider });
        return { dispose() {} };
      },
      registerDocumentPasteEditProvider(selector: string, provider: unknown, metadata: unknown) {
        state.pasteProviders.push({ selector, provider, metadata });
        return { dispose() {} };
      },
    },
    commands: {
      registerCommand(id: string, handler: (...args: any[]) => unknown) {
        state.commands.set(id, handler);
        return { dispose() {} };
      },
    },
  };

  return { vscode, state };
}

export function makeTextDocument(
  vscode: VsCodeApi,
  filePath: string,
  text: string,
): VsTextDocument & { version?: number } {
  return {
    uri: vscode.Uri.file(filePath),
    getText() {
      return text;
    },
    positionAt(offset: number) {
      const before = text.slice(0, offset);
      const lines = before.split('\n');
      return new vscode.Position(lines.length - 1, (lines[lines.length - 1] ?? '').length);
    },
  };
}

export function makeDataTransfer(entries: Record<string, Partial<VsDataTransferItem>>): VsDataTransfer {
  const map = new Map(Object.entries(entries));
  return {
    get(mime: string) {
      return map.get(mime) as VsDataTransferItem | undefined;
    },
  };
}

export function createWorkspaceFixture(registerCleanup: (fn: () => void) => void) {
  const base = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-vscode-oss-')));
  registerCleanup(() => fs.rmSync(base, { recursive: true, force: true }));
  const home = path.join(base, 'home');
  const workspace = path.join(base, 'workspace');
  const taskA = path.join(workspace, '.inbox', 'tasks', 'alpha');
  const taskB = path.join(workspace, '.inbox', 'tasks', 'beta');
  fs.mkdirSync(path.join(taskA, '.run'), { recursive: true });
  fs.mkdirSync(path.join(taskA, 'attachments'), { recursive: true });
  fs.mkdirSync(path.join(taskB, '.run'), { recursive: true });
  fs.mkdirSync(path.join(workspace, 'settings'), { recursive: true });
  fs.writeFileSync(path.join(workspace, 'settings', 'config.json'), '{}');
  fs.writeFileSync(path.join(workspace, 'new.md'), '# New request\n');

  fs.writeFileSync(
    path.join(taskA, '.run', 'session.json'),
    JSON.stringify({ title: 'Alpha Task', project: 'inbox' }),
  );
  fs.writeFileSync(
    path.join(taskA, 'receipt.md'),
    '---\nstatus: needs-you\n---\n\n# Alpha\n\n## Your reply\n\n',
  );
  fs.writeFileSync(path.join(taskA, 'attachments', 'notes.md'), 'line 1\nline 2\nline 3\n');

  fs.writeFileSync(
    path.join(taskB, '.run', 'session.json'),
    JSON.stringify({ title: 'Beta Task', project: 'inbox' }),
  );
  fs.writeFileSync(
    path.join(taskB, 'receipt.md'),
    '---\nstatus: running\n---\n\n# Beta\n\n## Your reply\n\n',
  );
  fs.writeFileSync(path.join(taskB, '.run', 'progress.log'), 'step 1\nstep 2\n');
  fs.writeFileSync(path.join(taskB, '.run', 'chat.md'), '# Chat Transcript\n');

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
