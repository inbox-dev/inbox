import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import {
  InboxClient,
  inside,
  localizeError,
  type ProjectGroup,
  performAction,
  queueSavedReply,
  readProgressTail,
  real,
  splitAnswer,
  type TaskAction,
  type TaskRecord,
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

export type WorkBucket = 'action' | 'doing' | 'done' | 'later';

const WORK_BUCKETS: readonly WorkBucket[] = ['action', 'doing', 'done', 'later'];
const AUTO_EXPAND_BUCKETS = new Set<WorkBucket>(['action', 'doing', 'done']);
const VIEW_DIRS = ['action', 'doing', 'done', 'later', '0-action', '1-doing', '2-done', '3-later'];
const ACTIONS: ReadonlyArray<{ action: TaskAction; label: string }> = [
  { action: 'now', label: 'doing' },
  { action: 'later', label: 'later' },
  { action: 'close', label: 'archive' },
  { action: 'restore', label: 'action' },
  { action: 'stop', label: 'stop' },
];

export function workBucketFor(task: Pick<TaskRecord, 'status' | 'fault'>): WorkBucket | undefined {
  switch (task.status) {
    case 'needs-you':
    case 'your-todo':
      return 'action';
    case 'running':
      return 'doing';
    case 'review':
      return 'done';
    case 'later':
      return 'later';
    case 'closed':
      return undefined;
    default:
      return task.fault ? 'action' : undefined;
  }
}

function matchesReceiptView(candidate: string, receiptPath: string): boolean {
  try {
    const candidateStat = fs.lstatSync(candidate);
    if (candidateStat.isSymbolicLink()) {
      return fs.realpathSync(candidate) === receiptPath;
    }
    if (candidateStat.isFile()) {
      const receiptStat = fs.statSync(receiptPath);
      return (
        candidateStat.ino !== 0 &&
        candidateStat.ino === receiptStat.ino &&
        candidateStat.dev === receiptStat.dev
      );
    }
  } catch {
    /* Ignore missing or broken view links. */
  }
  return false;
}

function findArchiveViewPath(task: TaskRecord): string | undefined {
  const archiveRoot = path.join(task.workspace.root, 'projects', task.project, 'archive');
  let months: string[];
  try {
    months = fs.readdirSync(archiveRoot);
  } catch {
    return undefined;
  }
  for (const month of months) {
    const monthDir = path.join(archiveRoot, month);
    let files: string[];
    try {
      files = fs.readdirSync(monthDir);
    } catch {
      continue;
    }
    for (const file of files) {
      if (!file.endsWith('.md')) continue;
      const candidate = path.join(monthDir, file);
      if (matchesReceiptView(candidate, task.receipt)) {
        return candidate;
      }
    }
  }
  return undefined;
}

export function findViewPath(task: TaskRecord | undefined): string {
  if (!task?.workspace?.root || !task?.receipt) return task?.receipt ?? '';
  const names: string[] = [];
  const add = (base: string) => {
    if (task.fault) names.push(`error-${base}.md`);
    names.push(`${base}.md`);
  };
  if (task.title) {
    add(task.title);
    add(`${task.title}-${task.id}`);
  }
  if (task.id) add(task.id);
  for (const dir of VIEW_DIRS) {
    for (const name of names) {
      const candidate = path.join(task.workspace.root, dir, name);
      if (matchesReceiptView(candidate, task.receipt)) {
        return candidate;
      }
    }
  }
  if (task.status === 'closed') {
    const archived = findArchiveViewPath(task);
    if (archived) return archived;
  }
  return task.receipt;
}

function formatDate(mtimeMs: number): string {
  const d = new Date(mtimeMs);
  if (Number.isNaN(d.getTime())) return '';
  return d.toISOString().slice(0, 10);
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
        return WORK_BUCKETS.map((bucket) => {
          const count = store.tasks.filter((task) => workBucketFor(task) === bucket).length;
          const collapsible =
            AUTO_EXPAND_BUCKETS.has(bucket) && count > 0
              ? vscode.TreeItemCollapsibleState.Expanded
              : vscode.TreeItemCollapsibleState.Collapsed;
          const item = new vscode.TreeItem(bucket, collapsible);
          item.bucket = bucket;
          item.description = String(count);
          return item;
        });
      }
      return store.tasks
        .filter((task) => workBucketFor(task) === parent.bucket)
        .map((task) => {
          const item = new vscode.TreeItem(task.title || task.id, vscode.TreeItemCollapsibleState.None);
          item.description = task.fault ? `${task.project} · error` : task.project;
          item.tooltip = `${task.project} · ${task.receipt}`;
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

export function createProjectsTree(vscode: VsCodeApi, store: TaskStore, language: () => string) {
  const changes = new vscode.EventEmitter<void>();
  const projectKey = (group: ProjectGroup) => `${group.workspace.root}::${group.name}`;
  const findGroup = (key: string | undefined): ProjectGroup | undefined =>
    store.projects().find((g) => projectKey(g) === key);

  const taskItem = (task: TaskRecord): VsTreeItem => {
    const item = new vscode.TreeItem(task.title || task.id, vscode.TreeItemCollapsibleState.None);
    item.description =
      task.status === 'closed' ? formatDate(task.updated) : (workBucketFor(task) ?? task.status);
    item.tooltip = task.receipt;
    item.resourceUri = vscode.Uri.file(task.receipt);
    item.contextValue = `inbox-task-${task.status}`;
    item.nodeKind = 'task';
    item.taskKey = task.key;
    item.command = {
      command: 'inbox.openReceipt',
      title: label(language(), 'openReceipt'),
      arguments: [task.key],
    };
    return item;
  };

  const provider = {
    onDidChangeTreeData: changes.event,
    refresh() {
      changes.fire();
    },
    getTreeItem(item: VsTreeItem) {
      return item;
    },
    getChildren(parent?: VsTreeItem): VsTreeItem[] {
      if (!parent) {
        return store.projects().map((group) => {
          const item = new vscode.TreeItem(group.name, vscode.TreeItemCollapsibleState.Collapsed);
          item.nodeKind = 'project';
          item.projectKey = projectKey(group);
          item.description = `${group.active.length} · ${group.archived.length}`;
          item.tooltip = group.dir;
          item.contextValue = 'inbox-project';
          return item;
        });
      }
      const group = findGroup(parent.projectKey);
      if (!group) return [];
      if (parent.nodeKind === 'project') {
        const items: VsTreeItem[] = [];
        if (fs.existsSync(group.indexPath)) {
          const idx = new vscode.TreeItem(
            label(language(), 'projectIndex'),
            vscode.TreeItemCollapsibleState.None,
          );
          idx.nodeKind = 'index';
          idx.description = group.name;
          idx.tooltip = group.indexPath;
          idx.command = {
            command: 'inbox.openProjectIndex',
            title: label(language(), 'openProjectIndex'),
            arguments: [group.indexPath],
          };
          items.push(idx);
        }
        if (group.active.length > 0) {
          const active = new vscode.TreeItem(
            label(language(), 'activeGroup'),
            vscode.TreeItemCollapsibleState.Expanded,
          );
          active.nodeKind = 'section';
          active.projectKey = parent.projectKey;
          active.sectionKind = 'active';
          active.description = String(group.active.length);
          items.push(active);
        }
        const archive = new vscode.TreeItem(
          label(language(), 'archiveGroup'),
          group.archived.length > 0
            ? vscode.TreeItemCollapsibleState.Collapsed
            : vscode.TreeItemCollapsibleState.None,
        );
        archive.nodeKind = 'section';
        archive.projectKey = parent.projectKey;
        archive.sectionKind = 'archived';
        archive.description = String(group.archived.length);
        items.push(archive);
        return items;
      }
      if (parent.nodeKind === 'section') {
        const list = parent.sectionKind === 'active' ? group.active : group.archived;
        return list.map(taskItem);
      }
      return [];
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
  const tree = createTaskTree(vscode, store, language);
  const projectsTree = createProjectsTree(vscode, store, language);
  const progress = createProgressProvider(vscode, store);
  const readOnlyView = createReadOnlyViewProvider(vscode, store);
  const refreshAll = () => {
    tree.provider.refresh();
    projectsTree.provider.refresh();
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
  register(vscode.window.registerTreeDataProvider('inbox.projects', projectsTree.provider));
  register(projectsTree.changes);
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
  register(
    vscode.commands.registerCommand('inbox.refresh', () => {
      reloadWorkspaces();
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
      'inbox.searchTasks',
      run(async () => {
        store.refresh();
        if (!store.tasks.length) {
          vscode.window.showInformationMessage(label(language(), 'noSearchResults'));
          return;
        }
        const items = store.tasks.map((task) => ({
          label: task.title || task.id,
          description: `${task.project} · ${workBucketFor(task) ?? 'archive'} · ${formatDate(task.updated)}`,
          detail: task.id,
          task,
        }));
        const picked = await vscode.window.showQuickPick(items, {
          placeHolder: label(language(), 'searchPlaceholder'),
        });
        if (!picked?.task) return;
        await openDocument(vscode.Uri.file(findViewPath(picked.task)), {
          viewColumn: vscode.ViewColumn.One,
          preview: false,
        });
      }),
    ),
  );
  register(
    vscode.commands.registerCommand(
      'inbox.openProjectIndex',
      run(async (indexPath: unknown) => {
        if (typeof indexPath !== 'string' || !indexPath) return;
        await openDocument(vscode.Uri.file(indexPath), {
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
              label: entry.action === 'stop' ? label(language(), 'stop') : entry.label,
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
  return { store, tree, projectsTree, progress, readOnlyView };
}
