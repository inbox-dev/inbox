'use strict';

const fs = require('node:fs');
const path = require('node:path');
const core = require('../sdk');
const { createLinkProvider, openLinkBeside } = require('./links');
const { createPasteProvider, createVisualPaste, pasteContext } = require('./paste');
const { createSplitLayout } = require('./layout');
const { label } = require('./labels');

const STATUSES = ['needs-you', 'your-todo', 'running', 'review', 'later', 'closed'];
const AUTO_EXPAND = new Set(['needs-you', 'your-todo', 'running', 'review']);
const VIEW_DIRS = ['0-error', '0-needs-you', '1-later', '2-running', '3-done', 'errors', 'needs-you', 'later', 'running', 'done'];
const ACTIONS = [
  { action: 'now', key: 'status.running' },
  { action: 'later', key: 'status.later' },
  { action: 'close', key: 'status.closed' },
  { action: 'restore', key: 'status.needs-you' },
  { action: 'stop', key: 'stop' },
];

function findViewPath(task) {
  if (!task?.workspace?.root || !task?.receipt) return task?.receipt;
  const names = [];
  if (task.title) names.push(`${task.title}.md`, `${task.title}-${task.id}.md`);
  if (task.id) names.push(`${task.id}.md`);
  for (const dir of VIEW_DIRS) {
    for (const name of names) {
      const candidate = path.join(task.workspace.root, dir, name);
      try {
        if (fs.lstatSync(candidate).isSymbolicLink() && fs.realpathSync(candidate) === task.receipt) {
          return candidate;
        }
      } catch { /* Ignore missing view links. */ }
    }
  }
  return task.receipt;
}

function createTaskTree(vscode, store, language) {
  const changes = new vscode.EventEmitter();
  const provider = {
    onDidChangeTreeData: changes.event,
    refresh() { store.refresh(); changes.fire(); },
    getTreeItem(item) { return item; },
    getChildren(parent) {
      if (!parent) return STATUSES.map(status => {
        const count = store.tasks.filter(task => task.status === status).length;
        const collapsible = AUTO_EXPAND.has(status) && count > 0
          ? vscode.TreeItemCollapsibleState.Expanded
          : vscode.TreeItemCollapsibleState.Collapsed;
        const item = new vscode.TreeItem(core.localize(language(), `status.${status}`), collapsible);
        item.status = status;
        item.description = String(count);
        return item;
      });
      return store.tasks.filter(task => task.status === parent.status).map(task => {
        const item = new vscode.TreeItem(task.title || task.id, vscode.TreeItemCollapsibleState.None);
        item.description = task.workspace.label || path.basename(task.workspace.root);
        item.tooltip = task.receipt;
        item.resourceUri = vscode.Uri.file(task.receipt);
        item.contextValue = `inbox-task-${task.status}`;
        item.command = { command: 'inbox.openReceipt', title: label(language(), 'openReceipt'), arguments: [task.key] };
        item.taskKey = task.key;
        return item;
      });
    },
  };
  return { provider, changes };
}

function progressUri(vscode, file) {
  return vscode.Uri.from({ scheme: 'inbox-progress', path: file });
}

function createProgressProvider(vscode, store) {
  const changes = new vscode.EventEmitter();
  return {
    onDidChange: changes.event,
    refresh(file) { changes.fire(progressUri(vscode, file)); },
    provideTextDocumentContent(uri) {
      const target = uri.fsPath || uri.path;
      const task = store.tasks.find(candidate => candidate.progress === target || candidate.progress === uri.path);
      if (!task) return '';
      return core.readProgressTail(task, 500);
    },
    dispose() { changes.dispose(); },
  };
}

function activate(context, vscode = require('vscode'), options = {}) {
  const config = () => vscode.workspace.getConfiguration('inbox');
  const language = () => {
    const chosen = config().get('language', 'auto');
    return chosen === 'en' || chosen === 'zh' ? chosen : (/^zh(?:[-_]|$)/i.test(vscode.env.language || '') ? 'zh' : 'en');
  };
  const configuredRoots = () => [
    ...(config().get('workspaceRoots', []) || []),
    ...(vscode.workspace.workspaceFolders || []).map(folder => folder.uri.fsPath),
  ];
  const store = new core.TaskStore(configuredRoots(), options.home);
  const tree = createTaskTree(vscode, store, language);
  const progress = createProgressProvider(vscode, store);
  const pasteProvider = createPasteProvider(vscode, store, language, () => config().get('longTextThreshold', 100));
  const visualPaste = createVisualPaste(
    vscode,
    store,
    language,
    () => config().get('longTextThreshold', 100),
    options.clipboard ? { readClipboard: options.clipboard.readClipboard } : {},
  );
  const lastAnswer = new Map();
  const register = disposable => context.subscriptions.push(disposable);
  const report = error => vscode.window.showErrorMessage(core.localizeError(error, language()));
  const run = handler => async (...args) => {
    try { return await handler(...args); } catch (error) { report(error); }
  };
  const updatePasteContext = () => {
    const file = vscode.window.tabGroups?.activeTabGroup?.activeTab?.input?.uri?.fsPath
      || vscode.window.activeTextEditor?.document?.uri?.fsPath;
    const enabled = !!(file && pasteContext(file, store));
    if (typeof vscode.commands?.executeCommand === 'function') {
      Promise.resolve(vscode.commands.executeCommand('setContext', 'inbox.pasteEditor', enabled)).catch(() => {});
    }
    return enabled;
  };
  const taskFrom = item => {
    if (typeof item === 'string') return store.getTask(item);
    if (item?.taskKey) return store.getTask(item.taskKey);
    const file = item?.resourceUri?.fsPath || vscode.window.activeTextEditor?.document?.uri.fsPath;
    return file ? store.getTask(file) : undefined;
  };
  const resolveReceiptTask = file => {
    let task = store.getTask(file);
    if (!task && store.workspaceFor(file)) {
      store.refresh();
      task = store.getTask(file);
    }
    return task;
  };
  const openDocument = async (uri, options = {}) => {
    if (typeof vscode.commands?.executeCommand === 'function') {
      return vscode.commands.executeCommand('vscode.open', uri, options);
    }
    return vscode.window.showTextDocument(uri, options);
  };

  register(vscode.window.registerTreeDataProvider('inbox.tasks', tree.provider));
  register(tree.changes);
  register(vscode.languages.registerDocumentLinkProvider('markdown', createLinkProvider(vscode, store, language)));
  register(vscode.languages.registerDocumentPasteEditProvider(
    'markdown',
    pasteProvider,
    {
      providedPasteEditKinds: [pasteProvider.kind],
      pasteMimeTypes: ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'text/uri-list', 'text/plain'],
    },
  ));
  register(vscode.workspace.registerTextDocumentContentProvider('inbox-progress', progress));
  register(progress);

  register(vscode.commands.registerCommand('inbox.openLinkBeside', run(input => openLinkBeside(vscode, store, input))));
  register(vscode.commands.registerCommand('inbox.pasteVisual', run(() => visualPaste.paste({ nativeFallback: true }))));
  register(vscode.commands.registerCommand('inbox.pasteClipboard', run(() => visualPaste.paste())));
  register(vscode.commands.registerCommand('box.tryPasteAttachments', async request => {
    try {
      return await visualPaste.paste({
        attachmentsOnly: true,
        file: request?.file,
        version: request?.version,
      }) === true;
    } catch {
      return false;
    }
  }));
  register(vscode.commands.registerCommand('inbox.refresh', () => {
    store.roots = configuredRoots();
    tree.provider.refresh();
    updatePasteContext();
  }));
  register(vscode.commands.registerCommand('inbox.newTask', run(async () => {
    const workspaces = store.workspaces;
    if (!workspaces.length) return;
    const selected = workspaces.length === 1 ? workspaces[0] : await vscode.window.showQuickPick(
      workspaces.map(workspace => ({ label: workspace.label || path.basename(workspace.root), workspace })),
      { placeHolder: label(language(), 'newTask') },
    );
    const workspace = selected?.workspace || (workspaces.length === 1 ? selected : undefined);
    if (!workspace) return;
    await openDocument(vscode.Uri.file(path.join(workspace.root, 'new.md')), { viewColumn: vscode.ViewColumn.One, preview: false });
  })));
  register(vscode.commands.registerCommand('inbox.openReceipt', run(async item => {
    const task = taskFrom(item);
    if (task) await openDocument(vscode.Uri.file(findViewPath(task)), { viewColumn: vscode.ViewColumn.One, preview: false });
  })));
  register(vscode.commands.registerCommand('inbox.openProgress', run(async item => {
    const task = taskFrom(item);
    if (task) {
      await vscode.window.showTextDocument(progressUri(vscode, task.progress), {
        viewColumn: vscode.ViewColumn.Two,
        preserveFocus: true,
        preview: true,
      });
    }
  })));
  register(vscode.commands.registerCommand('inbox.submitReply', run(async item => {
    const task = taskFrom(item);
    if (!task) return;
    const active = vscode.window.activeTextEditor?.document;
    const activeTask = active?.uri.scheme === 'file' ? store.getTask(active.uri.fsPath) : undefined;
    const text = activeTask?.receipt === task.receipt ? active.getText() : fs.readFileSync(task.receipt, 'utf8');
    const result = core.queueSavedReply(task, text);
    if (result) {
      lastAnswer.set(task.receipt, core.splitAnswer(text)?.answer || '');
      vscode.window.showInformationMessage(label(language(), 'replyQueued'));
    }
  })));
  register(vscode.commands.registerCommand('inbox.setStatus', run(async (item, selectedAction) => {
    const task = taskFrom(item);
    if (!task) return;
    let action = selectedAction;
    if (!action) {
      const choice = await vscode.window.showQuickPick(ACTIONS.map(entry => ({ label: entry.key === 'stop' ? label(language(), 'stop') : core.localize(language(), entry.key), action: entry.action })));
      action = choice?.action;
    }
    if (action) core.performAction(task, action);
  })));

  const remember = document => {
    if (document.uri.scheme !== 'file') return;
    const task = resolveReceiptTask(document.uri.fsPath);
    if (task) lastAnswer.set(task.receipt, core.splitAnswer(document.getText())?.answer || '');
  };
  for (const document of vscode.workspace.textDocuments || []) remember(document);
  register(vscode.workspace.onDidOpenTextDocument(remember));
  register(vscode.workspace.onDidSaveTextDocument(document => {
    if (document.uri.scheme !== 'file') return;
    const task = resolveReceiptTask(document.uri.fsPath);
    if (!task) return;
    const text = document.getText();
    const answer = core.splitAnswer(text)?.answer || '';
    if (!answer) {
      lastAnswer.set(task.receipt, '');
      return;
    }
    if (answer === lastAnswer.get(task.receipt)) return;
    try {
      core.queueSavedReply(task, text);
      lastAnswer.set(task.receipt, answer);
    } catch (error) { report(error); }
  }));

  if (typeof vscode.workspace.onDidChangeConfiguration === 'function') {
    register(vscode.workspace.onDidChangeConfiguration(event => {
      if (!event?.affectsConfiguration?.('inbox')) return;
      store.roots = configuredRoots();
      tree.provider.refresh();
      updatePasteContext();
    }));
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
    const client = new core.InboxClient(workspace.root);
    const sse = client.subscribeEvents({
      onEvent(ev) {
        if (ev?.type === 'task.created' || ev?.type === 'task.submitted' || ev?.type === 'task.status_changed' || ev?.type === 'receipt.published') {
          tree.provider.refresh();
        }
        if (ev?.type === 'progress.appended' && ev.task_id) {
          progress.refresh(path.join(workspace.root, 'tasks', ev.task_id, '.run', 'progress.log'));
        }
      },
      onError() { /* Fall back quietly to file-system watchers when daemon is offline. */ },
    });
    if (sse) register(sse);
    const tasksWatcher = vscode.workspace.createFileSystemWatcher(new vscode.RelativePattern(workspace.root, 'tasks/*/{receipt.md,.run/session.json}'));
    for (const event of ['onDidCreate', 'onDidChange', 'onDidDelete']) register(tasksWatcher[event](() => tree.provider.refresh()));
    register(tasksWatcher);
    const progressWatcher = vscode.workspace.createFileSystemWatcher(new vscode.RelativePattern(workspace.root, 'tasks/*/.run/progress.log'));
    for (const event of ['onDidCreate', 'onDidChange', 'onDidDelete']) register(progressWatcher[event](uri => progress.refresh(uri.fsPath)));
    register(progressWatcher);
  }
  return { store, tree, progress };
}

module.exports = { activate, createTaskTree, createProgressProvider, progressUri, findViewPath };
