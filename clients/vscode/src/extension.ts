import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import {
  InboxClient,
  inside,
  localizeError,
  queueSavedReply,
  readProgressTail,
  real,
  splitAnswer,
  type TaskRecord,
  TaskStore,
} from '../../sdk/src/index.ts';
import type { ClipboardSnapshot } from './clipboard.ts';
import { createSplitLayout } from './layout.ts';
import { createLinkProvider, type OpenLinkInput, openLinkBeside } from './links.ts';
import { createPasteProvider, createVisualPaste, pasteContext } from './paste.ts';
import type { VsCodeApi, VsDisposable, VsExtensionContext, VsTextDocument, VsUri } from './vscode-types.ts';

export function progressUri(vscode: VsCodeApi, file: string): VsUri {
  return vscode.Uri.from({ scheme: 'inbox-progress', path: file });
}

export function createProgressProvider(vscode: VsCodeApi, store: TaskStore) {
  const changes = new vscode.EventEmitter<VsUri>();
  return {
    onDidChange: changes.event,
    refresh(file: string) {
      changes.fire(progressUri(vscode, file));
    },
    provideTextDocumentContent(uri: VsUri): string {
      const target = uri.fsPath || uri.path;
      const task = store.tasks.find(
        (candidate) => candidate.progress === target || candidate.progress === uri.path,
      );
      if (!task) return '';
      return readProgressTail(task, 500);
    },
    dispose() {
      changes.dispose();
    },
  };
}

export function createReadOnlyViewProvider(vscode: VsCodeApi, store: TaskStore) {
  const changes = new vscode.EventEmitter<VsUri>();
  return {
    onDidChange: changes.event,
    refresh(file: string) {
      changes.fire(vscode.Uri.from({ scheme: 'inbox-view', path: file }));
    },
    provideTextDocumentContent(uri: VsUri): string {
      const target = uri.fsPath || uri.path;
      const physical = real(target);
      if (!physical) return '';
      const ws = store.workspaceFor(physical);
      if (!ws || !inside(physical, ws.root)) return '';
      try {
        const stat = fs.statSync(physical);
        if (!stat.isFile() || stat.size > 4 * 1024 * 1024) return '';
        return fs.readFileSync(physical, 'utf8');
      } catch {
        return '';
      }
    },
    dispose() {
      changes.dispose();
    },
  };
}

export interface ActivateOptions {
  home?: string;
  clipboard?: {
    readClipboard: (dest: string) => Promise<ClipboardSnapshot>;
  };
}

function loadDefaultVsCode(): VsCodeApi {
  if (typeof require === 'function') {
    return require('vscode') as VsCodeApi;
  }
  const req = createRequire(import.meta.url);
  return req('vscode') as VsCodeApi;
}

export function activate(
  context: VsExtensionContext,
  vscode: VsCodeApi = loadDefaultVsCode(),
  options: ActivateOptions = {},
) {
  const config = () => vscode.workspace.getConfiguration('inbox');
  const language = (): string => {
    const chosen = config().get<string>('language', 'auto');
    return chosen === 'en' || chosen === 'zh'
      ? chosen
      : /^zh(?:[-_]|$)/i.test(vscode.env.language || '')
        ? 'zh'
        : 'en';
  };
  const configuredRoots = (): string[] => [
    ...(config().get<string[]>('workspaceRoots', []) || []),
    ...(vscode.workspace.workspaceFolders || []).map((folder) => folder.uri.fsPath),
  ];
  const store = new TaskStore(configuredRoots(), options.home);
  const progress = createProgressProvider(vscode, store);
  const readOnlyView = createReadOnlyViewProvider(vscode, store);
  const refreshAll = () => {
    store.refresh();
  };
  const pasteProvider = createPasteProvider(vscode, store, language, () =>
    config().get('longTextThreshold', 100),
  );
  const visualPaste = createVisualPaste(
    vscode,
    store,
    language,
    () => config().get('longTextThreshold', 100),
    options.clipboard ? { readClipboard: options.clipboard.readClipboard } : {},
  );
  const lastAnswer = new Map<string, string>();
  const register = (disposable: VsDisposable) => context.subscriptions.push(disposable);
  const report = (error: unknown) => vscode.window.showErrorMessage(localizeError(error, language()));
  const run =
    <Args extends unknown[]>(handler: (...args: Args) => Promise<unknown> | unknown) =>
    async (...args: Args) => {
      try {
        return await handler(...args);
      } catch (error) {
        report(error);
        return undefined;
      }
    };
  const updatePasteContext = (): boolean => {
    const file =
      vscode.window.tabGroups?.activeTabGroup?.activeTab?.input?.uri?.fsPath ||
      vscode.window.activeTextEditor?.document?.uri?.fsPath;
    const enabled = Boolean(file && pasteContext(file, store));
    if (typeof vscode.commands?.executeCommand === 'function') {
      Promise.resolve(vscode.commands.executeCommand('setContext', 'inbox.pasteEditor', enabled)).catch(
        () => {},
      );
    }
    return enabled;
  };
  const resolveReceiptTask = (file: string): TaskRecord | undefined => {
    let task = store.getTask(file);
    if (!task && store.workspaceFor(file)) {
      store.refresh();
      task = store.getTask(file);
    }
    return task;
  };

  register(
    vscode.languages.registerDocumentLinkProvider('markdown', createLinkProvider(vscode, store, language)),
  );
  register(
    vscode.languages.registerDocumentPasteEditProvider('markdown', pasteProvider, {
      providedPasteEditKinds: [pasteProvider.kind],
      pasteMimeTypes: ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'text/uri-list', 'text/plain'],
    }),
  );
  register(vscode.workspace.registerTextDocumentContentProvider('inbox-progress', progress));
  register(progress);
  register(vscode.workspace.registerTextDocumentContentProvider('inbox-view', readOnlyView));
  register(readOnlyView);

  register(
    vscode.commands.registerCommand(
      'inbox.openLinkBeside',
      run((input: OpenLinkInput) => openLinkBeside(vscode, store, input)),
    ),
  );
  register(
    vscode.commands.registerCommand(
      'inbox.pasteVisual',
      run(() => visualPaste.paste({ nativeFallback: true })),
    ),
  );
  register(
    vscode.commands.registerCommand(
      'inbox.pasteClipboard',
      run(() => visualPaste.paste()),
    ),
  );
  register(
    vscode.commands.registerCommand(
      'box.tryPasteAttachments',
      async (request?: { file?: string; version?: number }) => {
        try {
          return (
            (await visualPaste.paste({
              attachmentsOnly: true,
              file: request?.file,
              version: request?.version,
            })) === true
          );
        } catch {
          return false;
        }
      },
    ),
  );

  const remember = (document: VsTextDocument) => {
    if (document.uri.scheme !== 'file') return;
    const task = resolveReceiptTask(document.uri.fsPath);
    if (task) lastAnswer.set(task.receipt, splitAnswer(document.getText())?.answer || '');
  };
  for (const document of vscode.workspace.textDocuments || []) remember(document);
  register(vscode.workspace.onDidOpenTextDocument(remember));
  register(
    vscode.workspace.onDidSaveTextDocument((document) => {
      if (document.uri.scheme !== 'file') return;
      const task = resolveReceiptTask(document.uri.fsPath);
      if (!task) return;
      const text = document.getText();
      const answer = splitAnswer(text)?.answer || '';
      if (!answer) {
        lastAnswer.set(task.receipt, '');
        return;
      }
      if (answer === lastAnswer.get(task.receipt)) return;
      try {
        queueSavedReply(task, text);
        lastAnswer.set(task.receipt, answer);
      } catch (error) {
        report(error);
      }
    }),
  );

  const workspaceListeners = new Map<string, VsDisposable>();
  const attachWorkspace = (root: string): VsDisposable => {
    const disposables: VsDisposable[] = [];
    let sse: VsDisposable | null = null;
    const connectSse = () => {
      sse?.dispose();
      sse = null;
      const client = new InboxClient(root);
      sse = client.subscribeEvents({
        onEvent(ev) {
          if (
            ev?.type === 'task.created' ||
            ev?.type === 'task.submitted' ||
            ev?.type === 'task.status_changed' ||
            ev?.type === 'receipt.published'
          ) {
            refreshAll();
          }
          if (ev?.type === 'progress.appended' && ev.task_id) {
            progress.refresh(path.join(root, '.inbox', 'tasks', ev.task_id, '.run', 'progress.log'));
          }
        },
        onError() {
          /* Fall back quietly to file-system watchers when daemon is offline. */
        },
      });
    };
    connectSse();

    const apiWatcher = vscode.workspace.createFileSystemWatcher(
      new vscode.RelativePattern(root, '.inbox/state/api.json'),
    );
    const onApiReady = () => {
      connectSse();
      refreshAll();
    };
    disposables.push(apiWatcher.onDidCreate(onApiReady), apiWatcher.onDidChange(onApiReady), apiWatcher);

    const tasksWatcher = vscode.workspace.createFileSystemWatcher(
      new vscode.RelativePattern(root, '.inbox/tasks/*/{receipt.md,.run/session.json}'),
    );
    for (const event of ['onDidCreate', 'onDidChange', 'onDidDelete'] as const) {
      disposables.push(tasksWatcher[event](refreshAll));
    }
    disposables.push(tasksWatcher);

    const progressWatcher = vscode.workspace.createFileSystemWatcher(
      new vscode.RelativePattern(root, '.inbox/tasks/*/.run/progress.log'),
    );
    for (const event of ['onDidCreate', 'onDidChange', 'onDidDelete'] as const) {
      disposables.push(progressWatcher[event]((uri) => progress.refresh(uri.fsPath)));
    }
    disposables.push(progressWatcher);

    const chatWatcher = vscode.workspace.createFileSystemWatcher(
      new vscode.RelativePattern(root, '.inbox/tasks/*/.run/chat.md'),
    );
    for (const event of ['onDidCreate', 'onDidChange', 'onDidDelete'] as const) {
      disposables.push(chatWatcher[event]((uri) => readOnlyView.refresh(uri.fsPath)));
    }
    disposables.push(chatWatcher);

    return {
      dispose() {
        sse?.dispose();
        sse = null;
        for (const item of disposables) item.dispose();
      },
    };
  };
  const syncWorkspaceListeners = () => {
    const activeRoots = new Set(store.workspaces.map((ws) => ws.root));
    for (const [root, listener] of workspaceListeners) {
      if (!activeRoots.has(root)) {
        listener.dispose();
        workspaceListeners.delete(root);
      }
    }
    for (const root of activeRoots) {
      if (!workspaceListeners.has(root)) {
        workspaceListeners.set(root, attachWorkspace(root));
      }
    }
  };
  register({
    dispose() {
      for (const listener of workspaceListeners.values()) listener.dispose();
      workspaceListeners.clear();
    },
  });

  const reloadWorkspaces = () => {
    store.roots = configuredRoots();
    refreshAll();
    syncWorkspaceListeners();
    updatePasteContext();
  };

  if (typeof vscode.workspace.onDidChangeConfiguration === 'function') {
    register(
      vscode.workspace.onDidChangeConfiguration((event) => {
        if (!event?.affectsConfiguration?.('inbox')) return;
        reloadWorkspaces();
      }),
    );
  }
  if (typeof vscode.workspace.onDidChangeWorkspaceFolders === 'function') {
    register(vscode.workspace.onDidChangeWorkspaceFolders(reloadWorkspaces));
  }
  if (typeof vscode.window.tabGroups?.onDidChangeTabs === 'function') {
    register(vscode.window.tabGroups.onDidChangeTabs(updatePasteContext));
  }
  if (typeof vscode.window.tabGroups?.onDidChangeTabGroups === 'function') {
    register(vscode.window.tabGroups.onDidChangeTabGroups(updatePasteContext));
  }
  if (typeof vscode.window.onDidChangeActiveTextEditor === 'function') {
    register(vscode.window.onDidChangeActiveTextEditor(updatePasteContext));
  }
  register(createSplitLayout(vscode, store));
  updatePasteContext();
  syncWorkspaceListeners();
  return { store, progress, readOnlyView };
}
