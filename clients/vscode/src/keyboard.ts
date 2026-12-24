import fs from 'node:fs';
import path from 'node:path';
import {
  availableTaskActions,
  extractReceiptLinks,
  listSwitchableTasks,
  performAction,
  pickNextPendingTask,
  type ReceiptLinkGroup,
  type ReceiptLinkItem,
  type TaskAction,
  type TaskRecord,
  type TaskStore,
  type TaskSwitchItem,
} from '../../sdk/src/index.ts';
import {
  focusReplyBottomInActiveEditor,
  openTaskReceiptInColumnOne,
  type SplitBindingController,
  tabUri,
  taskDisplayName,
} from './binding.ts';
import { type LabelKey, label } from './labels.ts';
import { type OpenLinkExternalHandler, openLinkBeside } from './links.ts';
import { pasteContext } from './paste.ts';
import type { VsCodeApi, VsQuickPickItem, VsTextDocument } from './vscode-types.ts';

const TRIAGE_AUTO_ADVANCE_ACTIONS = new Set<TaskAction>(['close', 'later', 'keep', 'idea', 'pin']);

interface TaskPickOption extends VsQuickPickItem {
  switchItem?: TaskSwitchItem;
}

interface LinkPickOption extends VsQuickPickItem {
  linkItem?: ReceiptLinkItem;
}

interface ActionPickOption extends VsQuickPickItem {
  action?: TaskAction;
}

interface HubPickOption extends VsQuickPickItem {
  run?: () => Promise<boolean>;
}

export interface KeyboardControllerOptions {
  language: () => string;
  autoAdvanceAfterAction: () => boolean;
  binding: SplitBindingController;
  external?: OpenLinkExternalHandler;
}

export interface KeyboardController {
  openHub(): Promise<boolean>;
  switchTask(): Promise<boolean>;
  openReceiptLink(): Promise<boolean>;
  focusReply(): Promise<boolean>;
  toggleSplitFocus(): Promise<boolean>;
  quickAction(): Promise<boolean>;
  nextPendingTask(): Promise<boolean>;
}

function formatText(language: string, key: LabelKey, vars: Record<string, string> = {}): string {
  let out: string = label(language, key);
  for (const [k, v] of Object.entries(vars)) {
    out = out.replaceAll(`{${k}}`, v);
  }
  return out;
}

function bucketIcon(bucket: string): string {
  switch (bucket) {
    case 'action':
      return '$(bell-dot)';
    case 'done':
      return '$(check)';
    case 'doing':
      return '$(sync~spin)';
    case 'later':
      return '$(clock)';
    case 'new':
      return '$(add)';
    default:
      return '$(inbox)';
  }
}

function bucketTitle(language: string, bucket: string): string {
  switch (bucket) {
    case 'action':
      return label(language, 'bucketAction');
    case 'done':
      return label(language, 'bucketDone');
    case 'doing':
      return label(language, 'bucketDoing');
    case 'later':
      return label(language, 'bucketLater');
    default:
      return label(language, 'bucketQuick');
  }
}

function linkGroupIcon(group: ReceiptLinkGroup, href: string): string {
  if (/^https?:\/\//i.test(href)) return '$(link-external)';
  switch (group) {
    case 'artifact':
      return '$(file-code)';
    case 'task':
      return '$(tasklist)';
    case 'log':
      return '$(output)';
    default:
      return '$(file)';
  }
}

function linkGroupLabel(language: string, group: ReceiptLinkGroup): string {
  switch (group) {
    case 'artifact':
      return label(language, 'groupArtifact');
    case 'task':
      return label(language, 'groupTask');
    case 'log':
      return label(language, 'groupLog');
    default:
      return label(language, 'groupOther');
  }
}

function actionMeta(language: string, action: TaskAction): { icon: string; desc: string } {
  switch (action) {
    case 'close':
      return { icon: '$(check-all)', desc: label(language, 'quickActionCloseDesc') };
    case 'later':
      return { icon: '$(clock)', desc: label(language, 'quickActionLaterDesc') };
    case 'keep':
    case 'idea':
      return { icon: '$(lightbulb)', desc: label(language, 'quickActionIdeaDesc') };
    case 'pin':
      return { icon: '$(pin)', desc: label(language, 'quickActionPinDesc') };
    case 'stop':
      return { icon: '$(debug-stop)', desc: label(language, 'quickActionStopDesc') };
    case 'now':
      return { icon: '$(play)', desc: label(language, 'quickActionNowDesc') };
    case 'restore':
      return { icon: '$(history)', desc: label(language, 'quickActionRestoreDesc') };
  }
}

function formatRelativeAge(updatedMs: number, language: string): string {
  if (!updatedMs) return '';
  const diffMin = Math.max(0, Math.floor((Date.now() - updatedMs) / 60000));
  if (diffMin < 1) return language === 'zh' ? '刚刚' : 'just now';
  if (diffMin < 60) return language === 'zh' ? `${diffMin}分钟前` : `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return language === 'zh' ? `${diffHr}小时前` : `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  return language === 'zh' ? `${diffDay}天前` : `${diffDay}d ago`;
}

async function setQuickPickContext(vscode: VsCodeApi, open: boolean): Promise<void> {
  if (typeof vscode.commands?.executeCommand !== 'function') return;
  try {
    await vscode.commands.executeCommand('setContext', 'inbox.quickPickOpen', open);
  } catch {
    // Ignore context update errors.
  }
}

export async function showInboxQuickPick<T extends VsQuickPickItem>(
  vscode: VsCodeApi,
  items: T[],
  options: { placeHolder: string },
): Promise<T | undefined> {
  await setQuickPickContext(vscode, true);
  try {
    if (typeof vscode.window.createQuickPick === 'function') {
      const separatorKind = vscode.QuickPickItemKind?.Separator ?? -1;
      const qp = vscode.window.createQuickPick<T>();
      qp.placeholder = options.placeHolder;
      qp.matchOnDescription = true;
      qp.matchOnDetail = true;
      qp.items = items;
      const firstSelectable = items.find((item) => item.kind !== separatorKind);
      if (firstSelectable) qp.activeItems = [firstSelectable];

      return await new Promise<T | undefined>((resolve) => {
        let settled = false;
        const finish = (choice: T | undefined) => {
          if (settled) return;
          settled = true;
          acceptDisp.dispose();
          hideDisp.dispose();
          qp.dispose();
          resolve(choice);
        };
        const acceptDisp = qp.onDidAccept(() => {
          const picked = qp.selectedItems[0] ?? qp.activeItems[0];
          if (picked && picked.kind === separatorKind) return;
          qp.hide();
          finish(picked);
        });
        const hideDisp = qp.onDidHide(() => {
          finish(undefined);
        });
        qp.show();
      });
    }
    const separatorKind = vscode.QuickPickItemKind?.Separator ?? -1;
    const selectable = items.filter((item) => item.kind !== separatorKind);
    return await vscode.window.showQuickPick(selectable, options);
  } finally {
    await setQuickPickContext(vscode, false);
  }
}

export function createKeyboardController(
  vscode: VsCodeApi,
  store: TaskStore,
  options: KeyboardControllerOptions,
): KeyboardController {
  const findOpenReceiptDoc = (task: TaskRecord): VsTextDocument | undefined => {
    for (const doc of vscode.workspace.textDocuments || []) {
      if (doc.uri.scheme !== 'file' || !doc.uri.fsPath) continue;
      if (store.getTask(doc.uri.fsPath)?.id === task.id) return doc;
    }
    return undefined;
  };

  const readReceiptContent = (task: TaskRecord): string => {
    const openDoc = findOpenReceiptDoc(task);
    if (openDoc) return openDoc.getText();
    try {
      return fs.readFileSync(task.receipt, 'utf8');
    } catch {
      return '';
    }
  };

  const activeFocusedTask = (): TaskRecord | undefined => {
    const activeGroup = vscode.window.tabGroups?.activeTabGroup;
    const activeTab = activeGroup?.activeTab;
    const uri = tabUri(activeTab);
    if (uri?.scheme === 'file' && uri.fsPath) {
      const direct = store.getTask(uri.fsPath);
      if (direct) return direct;
    }
    if (activeGroup?.viewColumn === vscode.ViewColumn.Two) {
      const rightOwner = options.binding.resolveOwnerTask(activeTab);
      if (rightOwner) return rightOwner;
    }
    return options.binding.activeLeftTask() ?? options.binding.activeRightOwner();
  };

  const preferredWorkspaceRoot = (): string | undefined => {
    for (const folder of vscode.workspace.workspaceFolders || []) {
      const ws = store.workspaceFor(folder.uri.fsPath);
      if (ws) return ws.root;
    }
    const left = options.binding.activeLeftTask();
    if (left) return left.workspace.root;
    return store.workspaces[0]?.root;
  };

  const openNewFile = async (workspaceRoot: string): Promise<boolean> => {
    const target = path.join(workspaceRoot, 'new.md');
    if (!fs.existsSync(target)) return false;
    const uri = vscode.Uri.file(target);
    const openOpts = { viewColumn: vscode.ViewColumn.One, preview: false, preserveFocus: false };
    if (typeof vscode.commands?.executeCommand === 'function') {
      await vscode.commands.executeCommand('vscode.open', uri, openOpts);
    } else {
      await vscode.window.showTextDocument(uri, openOpts);
    }
    return true;
  };

  const switchTask = async (): Promise<boolean> => {
    store.refresh();
    const lang = options.language();
    const wsRoot = preferredWorkspaceRoot();
    const candidates = wsRoot ? store.tasks.filter((t) => t.workspace.root === wsRoot) : store.tasks;
    const current = activeFocusedTask();
    const hasNew = Boolean(wsRoot && fs.existsSync(path.join(wsRoot, 'new.md')));
    const switchItems = listSwitchableTasks(candidates, current?.id, hasNew);
    if (switchItems.length === 0) {
      vscode.window.showInformationMessage(label(lang, 'switchTaskEmpty'));
      return false;
    }

    const separatorKind = vscode.QuickPickItemKind?.Separator;
    const pickItems: TaskPickOption[] = [];
    let lastBucket = '';
    for (const item of switchItems) {
      const sectionKey = item.kind === 'new' ? 'new' : item.bucket;
      if (separatorKind !== undefined && sectionKey !== lastBucket) {
        pickItems.push({
          label: bucketTitle(lang, sectionKey),
          kind: separatorKind,
        });
        lastBucket = sectionKey;
      }
      if (item.kind === 'new') {
        pickItems.push({
          label: `${bucketIcon('new')} ${label(lang, 'switchTaskNewLabel')}`,
          description: 'new · new.md',
          switchItem: item,
        });
        continue;
      }
      const task = item.task;
      if (!task) continue;
      const title = task.title?.trim() || task.id;
      const age = formatRelativeAge(task.updated, lang);
      const currentTag = item.current ? ` · ${label(lang, 'switchTaskCurrentTag')}` : '';
      const descParts = [item.bucket, task.project, age].filter(Boolean);
      pickItems.push({
        label: `${bucketIcon(item.bucket)} ${title}`,
        description: `${descParts.join(' · ')}${currentTag}`,
        detail: task.title && task.title !== task.id ? task.id : undefined,
        switchItem: item,
      });
    }

    const chosen = await showInboxQuickPick(vscode, pickItems, {
      placeHolder: label(lang, 'switchTaskPlaceholder'),
    });
    if (!chosen?.switchItem) return false;

    if (chosen.switchItem.kind === 'new') {
      return wsRoot ? openNewFile(wsRoot) : false;
    }
    if (!chosen.switchItem.task) return false;
    await openTaskReceiptInColumnOne(vscode, chosen.switchItem.task, { preserveFocus: false });
    return true;
  };

  const openReceiptLink = async (): Promise<boolean> => {
    store.refresh();
    const lang = options.language();
    const task = activeFocusedTask();
    if (!task) {
      vscode.window.showInformationMessage(label(lang, 'openLinkNeedReceipt'));
      return false;
    }
    const text = readReceiptContent(task);
    const links = extractReceiptLinks(text);
    if (links.length === 0) {
      vscode.window.showInformationMessage(label(lang, 'openLinkEmpty'));
      return false;
    }

    const pickItems: LinkPickOption[] = links.map((item, idx) => {
      const groupTag = linkGroupLabel(lang, item.group);
      const earlierTag = item.earlier ? ` · ${label(lang, 'openLinkEarlierTag')}` : '';
      return {
        label: `${linkGroupIcon(item.group, item.href)} ${idx + 1}. ${item.label}`,
        description: `${groupTag}${earlierTag}`,
        detail: item.href,
        linkItem: item,
      };
    });

    const chosen = await showInboxQuickPick(vscode, pickItems, {
      placeHolder: label(lang, 'openLinkPlaceholder'),
    });
    if (!chosen?.linkItem) return false;

    await openLinkBeside(
      vscode,
      store,
      { href: chosen.linkItem.href, source: task.receipt },
      {
        external: options.external,
        binding: options.binding,
        preferDefaultOpen: true,
        preserveFocus: true,
      },
    );
    return true;
  };

  const focusReply = async (): Promise<boolean> => {
    store.refresh();
    const lang = options.language();
    const activeGroup = vscode.window.tabGroups?.activeTabGroup;
    const activeTab = activeGroup?.activeTab;
    const activeUri = tabUri(activeTab);

    // If user is currently in the right pane looking at a bound artifact, jump directly
    // to THAT artifact's owning task receipt so they never reply to the wrong task.
    if (activeGroup?.viewColumn === vscode.ViewColumn.Two) {
      const rightOwner = options.binding.resolveOwnerTask(activeTab);
      const leftTask = options.binding.activeLeftTask();
      const targetTask = rightOwner ?? leftTask;
      if (!targetTask) {
        vscode.window.showInformationMessage(label(lang, 'noReceiptToReply'));
        return false;
      }
      if (!leftTask || leftTask.id !== targetTask.id) {
        await openTaskReceiptInColumnOne(vscode, targetTask, { preserveFocus: false });
      } else {
        await vscode.commands.executeCommand?.('workbench.action.focusFirstEditorGroup');
      }
      await focusReplyBottomInActiveEditor(vscode, targetTask.receipt);
      return true;
    }

    // Already in Group 1 (or single pane) on an Inbox primary document (receipt or new.md).
    if (activeUri?.scheme === 'file' && activeUri.fsPath && pasteContext(activeUri.fsPath, store)) {
      await focusReplyBottomInActiveEditor(vscode, activeUri.fsPath);
      return true;
    }

    const leftTask = options.binding.activeLeftTask();
    if (leftTask) {
      await vscode.commands.executeCommand?.('workbench.action.focusFirstEditorGroup');
      await focusReplyBottomInActiveEditor(vscode, leftTask.receipt);
      return true;
    }

    vscode.window.showInformationMessage(label(lang, 'noReceiptToReply'));
    return false;
  };

  const toggleSplitFocus = async (): Promise<boolean> => {
    const lang = options.language();
    const tabGroups = vscode.window.tabGroups;
    const groups = tabGroups?.all || [];
    const active = tabGroups?.activeTabGroup;
    const hasSecond = groups.length >= 2 || groups.some((g) => g.viewColumn === vscode.ViewColumn.Two);
    if (!hasSecond) {
      vscode.window.showInformationMessage(label(lang, 'noSplitToToggle'));
      return false;
    }
    if (active?.viewColumn === vscode.ViewColumn.One) {
      await vscode.commands.executeCommand?.('workbench.action.focusSecondEditorGroup');
      return true;
    }
    await vscode.commands.executeCommand?.('workbench.action.focusFirstEditorGroup');
    return true;
  };

  const nextPendingTask = async (): Promise<boolean> => {
    store.refresh();
    const lang = options.language();
    const wsRoot = preferredWorkspaceRoot();
    const candidates = wsRoot ? store.tasks.filter((t) => t.workspace.root === wsRoot) : store.tasks;
    const current = activeFocusedTask();
    const next = pickNextPendingTask(candidates, current?.id);
    if (!next) {
      vscode.window.showInformationMessage(label(lang, 'noPendingTask'));
      return false;
    }
    if (current && next.id === current.id) {
      vscode.window.showInformationMessage(label(lang, 'alreadyOnlyPendingTask'));
      return false;
    }
    await openTaskReceiptInColumnOne(vscode, next, { preserveFocus: false });
    return true;
  };

  const runTaskAction = async (task: TaskRecord, action: TaskAction): Promise<boolean> => {
    const lang = options.language();
    const taskName = taskDisplayName(task, 40);
    performAction(task, action);
    vscode.window.showInformationMessage(formatText(lang, 'quickActionQueued', { action, task: taskName }));

    if (options.autoAdvanceAfterAction() && TRIAGE_AUTO_ADVANCE_ACTIONS.has(action)) {
      store.refresh();
      const wsRoot = task.workspace.root;
      const remaining = store.tasks.filter((t) => t.workspace.root === wsRoot && t.id !== task.id);
      const next = pickNextPendingTask(remaining);
      if (next) {
        await openTaskReceiptInColumnOne(vscode, next, { preserveFocus: false });
      }
    }
    return true;
  };

  const quickAction = async (): Promise<boolean> => {
    store.refresh();
    const lang = options.language();
    const task = activeFocusedTask();
    if (!task) {
      vscode.window.showInformationMessage(label(lang, 'quickActionNeedTask'));
      return false;
    }
    const actions = availableTaskActions(task.status);
    const taskName = taskDisplayName(task, 40);
    const pickItems: ActionPickOption[] = actions.map((action) => {
      const meta = actionMeta(lang, action);
      return {
        label: `${meta.icon} ${action}`,
        description: meta.desc,
        action,
      };
    });

    const chosen = await showInboxQuickPick(vscode, pickItems, {
      placeHolder: formatText(lang, 'quickActionPlaceholder', { task: taskName }),
    });
    if (!chosen?.action) return false;
    return runTaskAction(task, chosen.action);
  };

  const openHub = async (): Promise<boolean> => {
    store.refresh();
    const lang = options.language();
    const isMac = process.platform === 'darwin';
    const shortcut = (mac: string, other: string) => (isMac ? mac : other);
    const separatorKind = vscode.QuickPickItemKind?.Separator;
    const wsRoot = preferredWorkspaceRoot();
    const candidates = wsRoot ? store.tasks.filter((t) => t.workspace.root === wsRoot) : store.tasks;
    const current = activeFocusedTask();
    const mismatch = options.binding.getMismatchState();
    const hasNew = Boolean(wsRoot && fs.existsSync(path.join(wsRoot, 'new.md')));
    const groups = vscode.window.tabGroups?.all || [];
    const hasSplit = groups.length >= 2 || groups.some((g) => g.viewColumn === vscode.ViewColumn.Two);
    const switchItems = listSwitchableTasks(candidates, current?.id, false);
    const pendingItems = switchItems.filter((i) => i.bucket === 'action' || i.bucket === 'done');

    const items: HubPickOption[] = [];

    if (mismatch.mismatched && mismatch.rightOwner) {
      const rightName = taskDisplayName(mismatch.rightOwner, 32);
      items.push({
        label: `$(warning) ${formatText(lang, 'hubAlignLabel', { right: rightName })}`,
        description: label(lang, 'hubAlignDesc'),
        run: () => options.binding.alignLeftToRight(),
      });
    }

    if (separatorKind !== undefined) {
      items.push({ label: label(lang, 'hubSectionQuick'), kind: separatorKind });
    }

    if (current) {
      const linkCount = extractReceiptLinks(readReceiptContent(current)).length;
      if (linkCount > 0) {
        items.push({
          label: `$(file-code) ${label(lang, 'hubOpenLinkLabel')}`,
          description: `${shortcut('⌘⇧O', 'Ctrl+Shift+O')} · ${formatText(lang, 'hubOpenLinkDesc', { count: String(linkCount) })}`,
          run: () => openReceiptLink(),
        });
      }
      const replyLabel =
        vscode.window.tabGroups?.activeTabGroup?.viewColumn === vscode.ViewColumn.Two && mismatch.rightOwner
          ? formatText(lang, 'hubFocusReplyForTaskLabel', {
              task: taskDisplayName(mismatch.rightOwner, 30),
            })
          : label(lang, 'hubFocusReplyLabel');
      items.push({
        label: `$(edit) ${replyLabel}`,
        description: shortcut('⌘⇧R', 'Ctrl+Shift+R'),
        run: () => focusReply(),
      });
    }

    items.push({
      label: `$(arrow-swap) ${label(lang, 'hubSwitchTaskLabel')}`,
      description: `${shortcut('⌘⇧J', 'Ctrl+Shift+J')} · ${formatText(lang, 'hubSwitchTaskDesc', { count: String(pendingItems.length) })}`,
      run: () => switchTask(),
    });

    if (hasSplit) {
      items.push({
        label: `$(layout-sidebar-right) ${label(lang, 'hubToggleSplitLabel')}`,
        description: shortcut('⌃⌘L', 'Ctrl+Alt+L'),
        run: () => toggleSplitFocus(),
      });
    }

    if (hasNew && wsRoot) {
      items.push({
        label: `$(add) ${label(lang, 'hubNewTaskLabel')}`,
        description: 'new.md',
        run: () => openNewFile(wsRoot),
      });
    }

    if (current) {
      const taskName = taskDisplayName(current, 32);
      if (separatorKind !== undefined) {
        items.push({
          label: `${formatText(lang, 'hubSectionTaskActions', { task: taskName })} (${shortcut('⌘⇧A', 'Ctrl+Shift+A')})`,
          kind: separatorKind,
        });
      }
      for (const action of availableTaskActions(current.status)) {
        const meta = actionMeta(lang, action);
        items.push({
          label: `${meta.icon} ${action}`,
          description: meta.desc,
          run: () => runTaskAction(current, action),
        });
      }
    }

    if (switchItems.length > 0) {
      if (separatorKind !== undefined) {
        items.push({ label: label(lang, 'hubSectionPending'), kind: separatorKind });
      }
      for (const item of switchItems.slice(0, 8)) {
        if (!item.task) continue;
        const task = item.task;
        const title = task.title?.trim() || task.id;
        const age = formatRelativeAge(task.updated, lang);
        const currentTag = item.current ? ` · ${label(lang, 'switchTaskCurrentTag')}` : '';
        const descParts = [item.bucket, task.project, age].filter(Boolean);
        items.push({
          label: `${bucketIcon(item.bucket)} ${title}`,
          description: `${descParts.join(' · ')}${currentTag}`,
          detail: task.title && task.title !== task.id ? task.id : undefined,
          run: async () => {
            await openTaskReceiptInColumnOne(vscode, task, { preserveFocus: false });
            return true;
          },
        });
      }
    }

    const chosen = await showInboxQuickPick(vscode, items, {
      placeHolder: label(lang, 'hubPlaceholder'),
    });
    if (!chosen?.run) return false;
    return chosen.run();
  };

  return {
    openHub,
    switchTask,
    openReceiptLink,
    focusReply,
    toggleSplitFocus,
    quickAction,
    nextPendingTask,
  };
}
