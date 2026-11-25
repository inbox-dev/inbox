import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import {
  InboxClient,
  localize,
  localizeError,
  performAction,
  queueSavedReply,
  readProgressTail,
  STATUSES,
  splitAnswer,
  type TaskAction,
  type TaskRecord,
  type TaskStatus,
  TaskStore,
} from '../../sdk/src/index.ts';
import type { ClipboardSnapshot } from './clipboard.ts';
import { label } from './labels.ts';
import { createSplitLayout } from './layout.ts';
import { createLinkProvider, type OpenLinkInput, openLinkBeside } from './links.ts';
import { createPasteProvider, createVisualPaste, pasteContext } from './paste.ts';
import type {
  VsCodeApi,
  VsDisposable,
  VsExtensionContext,
  VsTextDocument,
  VsTreeItem,
  VsUri,
} from './vscode-types.ts';

const AUTO_EXPAND = new Set<TaskStatus>(['needs-you', 'your-todo', 'running', 'review']);
const VIEW_DIRS = [
  '0-error',
  '0-needs-you',
  '1-later',
  '2-running',
  '3-done',
  'errors',
  'needs-you',
  'later',
  'running',
  'done',
];
const ACTIONS: ReadonlyArray<{ action: TaskAction; key: string }> = [
  { action: 'now', key: 'status.running' },
  { action: 'later', key: 'status.later' },
  { action: 'close', key: 'status.closed' },
  { action: 'restore', key: 'status.needs-you' },
  { action: 'stop', key: 'stop' },
];

export function findViewPath(task: TaskRecord | undefined): string {
  if (!task?.workspace?.root || !task?.receipt) return task?.receipt ?? '';
  const names: string[] = [];
  if (task.title) names.push(`${task.title}.md`, `${task.title}-${task.id}.md`);
  if (task.id) names.push(`${task.id}.md`);
  for (const dir of VIEW_DIRS) {
    for (const name of names) {
      const candidate = path.join(task.workspace.root, dir, name);
      try {
        if (fs.lstatSync(candidate).isSymbolicLink() && fs.realpathSync(candidate) === task.receipt) {
          return candidate;
        }
      } catch {
        /* Ignore missing view links. */
      }
    }
  }
  return task.receipt;
}

export function createTaskTree(vscode: VsCodeApi, store: TaskStore, language: () => string) {
  const changes = new vscode.EventEmitter<void>();
  const provider = {
    onDidChangeTreeData: changes.event,
    refresh() {
      store.refresh();
      changes.fire();
    },
    getTreeItem(item: VsTreeItem) {
      return item;
    },
    getChildren(parent?: VsTreeItem): VsTreeItem[] {
      if (!parent) {
        return STATUSES.map((status) => {
          const count = store.tasks.filter((task) => task.status === status).length;
          const collapsible =
            AUTO_EXPAND.has(status) && count > 0
              ? vscode.TreeItemCollapsibleState.Expanded
              : vscode.TreeItemCollapsibleState.Collapsed;
          const item = new vscode.TreeItem(localize(language(), `status.${status}`), collapsible);
          item.status = status;
          item.description = String(count);
          return item;
        });
      }
      return store.tasks
        .filter((task) => task.status === parent.status)
        .map((task) => {
          const item = new vscode.TreeItem(task.title || task.id, vscode.TreeItemCollapsibleState.None);
          item.description = task.workspace.label || path.basename(task.workspace.root);
          item.tooltip = task.receipt;
          item.resourceUri = vscode.Uri.file(task.receipt);
          item.contextValue = `inbox-task-${task.status}`;
          item.command = {
            command: 'inbox.openReceipt',
            title: label(language(), 'openReceipt'),
            arguments: [task.key],
          };
          item.taskKey = task.key;
          return item;
        });
    },
  };
  return { provider, changes };
}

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

export interface ActivateOptions {
  home?: string;
  clipboard?: {
    readClipboard: (dest: string) => Promise<ClipboardSnapshot>;
  };
}

function loadDefaultVsCode(): VsCodeApi {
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
  const tree = createTaskTree(vscode, store, language);
  const progress = createProgressProvider(vscode, store);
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
  const taskFrom = (item: unknown): TaskRecord | undefined => {
    if (typeof item === 'string') return store.getTask(item);
    const obj = item as { taskKey?: string; resourceUri?: VsUri } | undefined;
    if (obj?.taskKey) return store.getTask(obj.taskKey);
    const file = obj?.resourceUri?.fsPath || vscode.window.activeTextEditor?.document?.uri.fsPath;
    return file ? store.getTask(file) : undefined;
  };
  const resolveReceiptTask = (file: string): TaskRecord | undefined => {
    let task = store.getTask(file);
    if (!task && store.workspaceFor(file)) {
      store.refresh();
      task = store.getTask(file);
    }
    return task;
  };
  const openDocument = async (uri: VsUri, openOptions: Record<string, unknown> = {}) => {
    if (typeof vscode.commands?.executeCommand === 'function') {
      return vscode.commands.executeCommand('vscode.open', uri, openOptions);
    }
    return vscode.window.showTextDocument(uri, openOptions);
  };

  register(vscode.window.registerTreeDataProvider('inbox.tasks', tree.provider));
  register(tree.changes);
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
  register(
    vscode.commands.registerCommand('inbox.refresh', () => {
      store.roots = configuredRoots();
      tree.provider.refresh();
      updatePasteContext();
    }),
  );
  register(
    vscode.commands.registerCommand(
      'inbox.newTask',
      run(async () => {
        const workspaces = store.workspaces;
        if (!workspaces.length) return;
        const selected =
          workspaces.length === 1
            ? { label: '', workspace: workspaces[0] }
            : await vscode.window.showQuickPick(
                workspaces.map((workspace) => ({
                  label: workspace.label || path.basename(workspace.root),
                  workspace,
                })),
                { placeHolder: label(language(), 'newTask') },
              );
        const workspace = selected?.workspace;
        if (!workspace) return;
        await openDocument(vscode.Uri.file(path.join(workspace.root, 'new.md')), {
          viewColumn: vscode.ViewColumn.One,
          preview: false,
        });
      }),
    ),
  );
  register(
    vscode.commands.registerCommand(
      'inbox.openReceipt',
      run(async (item: unknown) => {
        const task = taskFrom(item);
        if (task) {
          await openDocument(vscode.Uri.file(findViewPath(task)), {
            viewColumn: vscode.ViewColumn.One,
            preview: false,
          });
        }
      }),
    ),
  );
  register(
    vscode.commands.registerCommand(
      'inbox.openProgress',
      run(async (item: unknown) => {
        const task = taskFrom(item);
        if (task) {
          await vscode.window.showTextDocument(progressUri(vscode, task.progress), {
            viewColumn: vscode.ViewColumn.Two,
            preserveFocus: true,
            preview: true,
          });
        }
      }),
    ),
  );
  register(
    vscode.commands.registerCommand(
      'inbox.submitReply',
      run(async (item: unknown) => {
        const task = taskFrom(item);
        if (!task) return;
        const active = vscode.window.activeTextEditor?.document;
        const activeTask = active?.uri.scheme === 'file' ? store.getTask(active.uri.fsPath) : undefined;
        const text =
          active && activeTask?.receipt === task.receipt
            ? active.getText()
            : fs.readFileSync(task.receipt, 'utf8');
        const result = queueSavedReply(task, text);
        if (result) {
          lastAnswer.set(task.receipt, splitAnswer(text)?.answer || '');
          vscode.window.showInformationMessage(label(language(), 'replyQueued'));
        }
      }),
    ),
  );
  register(
    vscode.commands.registerCommand(
      'inbox.setStatus',
      run(async (item: unknown, selectedAction?: TaskAction) => {
        const task = taskFrom(item);
        if (!task) return;
        let action: TaskAction | undefined = selectedAction;
        if (!action) {
          const choice = await vscode.window.showQuickPick(
            ACTIONS.map((entry) => ({
              label: entry.key === 'stop' ? label(language(), 'stop') : localize(language(), entry.key),
              action: entry.action,
            })),
          );
          action = choice?.action;
        }
        if (action) performAction(task, action);
      }),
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

  if (typeof vscode.workspace.onDidChangeConfiguration === 'function') {
    register(
      vscode.workspace.onDidChangeConfiguration((event) => {
        if (!event?.affectsConfiguration?.('inbox')) return;
        store.roots = configuredRoots();
        tree.provider.refresh();
        updatePasteContext();
      }),
    );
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

  for (const workspace of store.workspaces) {
    const client = new InboxClient(workspace.root);
    const sse = client.subscribeEvents({
      onEvent(ev) {
        if (
          ev?.type === 'task.created' ||
          ev?.type === 'task.submitted' ||
          ev?.type === 'task.status_changed' ||
          ev?.type === 'receipt.published'
        ) {
          tree.provider.refresh();
        }
        if (ev?.type === 'progress.appended' && ev.task_id) {
          progress.refresh(path.join(workspace.root, 'tasks', ev.task_id, '.run', 'progress.log'));
        }
      },
      onError() {
        /* Fall back quietly to file-system watchers when daemon is offline. */
      },
    });
    if (sse) register(sse);
    const tasksWatcher = vscode.workspace.createFileSystemWatcher(
      new vscode.RelativePattern(workspace.root, 'tasks/*/{receipt.md,.run/session.json}'),
    );
    for (const event of ['onDidCreate', 'onDidChange', 'onDidDelete'] as const) {
      register(tasksWatcher[event](() => tree.provider.refresh()));
    }
    register(tasksWatcher);
    const progressWatcher = vscode.workspace.createFileSystemWatcher(
      new vscode.RelativePattern(workspace.root, 'tasks/*/.run/progress.log'),
    );
    for (const event of ['onDidCreate', 'onDidChange', 'onDidDelete'] as const) {
      register(progressWatcher[event]((uri) => progress.refresh(uri.fsPath)));
    }
    register(progressWatcher);
  }
  return { store, tree, progress };
}
