import fs from 'node:fs';
import path from 'node:path';
import {
  extractReceiptLinks,
  extractTaskIdFromPath,
  findVisibleTaskPath,
  parseLink,
  real,
  splitAnswer,
  submitReply,
  type TaskRecord,
  type TaskStore,
} from '../../sdk/src/index.ts';
import { type LabelKey, label } from './labels.ts';
import { pasteContext, VISUAL_EDITOR_ID } from './paste.ts';
import type {
  VsCodeApi,
  VsDisposable,
  VsFileDecoration,
  VsMemento,
  VsStatusBarItem,
  VsTab,
  VsTabGroup,
  VsTextDocument,
  VsUri,
} from './vscode-types.ts';

export type SplitSyncMode = 'task-scoped' | 'follow-focus' | 'warn-only';

export const DEFAULT_SPLIT_SYNC_MODE: SplitSyncMode = 'task-scoped';
const BINDINGS_STATE_KEY = 'inbox.artifactBindings.v1';
const SLOTS_STATE_KEY = 'inbox.taskRightSlots.v1';
const MAX_PERSISTED_BINDINGS = 200;
const MAX_PERSISTED_SLOTS = 50;
const MAX_RESTORE_TABS = 3;
const DEFAULT_SYNC_DEBOUNCE_MS = 220;

export function normalizeSplitSyncMode(raw: unknown): SplitSyncMode {
  if (raw === 'task-scoped' || raw === 'follow-focus' || raw === 'warn-only') return raw;
  return DEFAULT_SPLIT_SYNC_MODE;
}

function normalizeHref(href: string): string {
  if (/^vscode:\/\/file\//i.test(href)) return `file:///${href.slice('vscode://file/'.length)}`;
  return href;
}

export function tabUri(tab: VsTab | undefined): VsUri | undefined {
  const input = tab?.input as { uri?: VsUri; modified?: VsUri } | undefined;
  return input?.uri ?? input?.modified;
}

export function normalizeUriKey(uri: VsUri | undefined): string {
  if (!uri) return '';
  if (uri.scheme === 'file') {
    const rawPath = uri.fsPath || uri.path;
    if (!rawPath) return '';
    return `file:${real(rawPath) || path.resolve(rawPath)}`;
  }
  if (uri.scheme === 'inbox-progress' || uri.scheme === 'inbox-view') {
    const rawPath = uri.fsPath || uri.path;
    if (!rawPath) return '';
    return `${uri.scheme}:${real(rawPath) || path.resolve(rawPath)}`;
  }
  return `${uri.scheme}:${uri.fsPath || uri.path}`;
}

export function tabArtifactKey(tab: VsTab | undefined): string {
  const uri = tabUri(tab);
  if (uri) return normalizeUriKey(uri);
  const viewType = tab?.input?.viewType;
  if (viewType) return `webview:${viewType}:${tab?.label || ''}`;
  return '';
}

function formatText(language: string, key: LabelKey, vars: Record<string, string> = {}): string {
  let out: string = label(language, key);
  for (const [k, v] of Object.entries(vars)) {
    out = out.replaceAll(`{${k}}`, v);
  }
  return out;
}

export function taskDisplayName(task: TaskRecord, maxLen = 28): string {
  const raw = task.title?.trim() || task.id;
  if (raw.length <= maxLen) return raw;
  return `${raw.slice(0, Math.max(1, maxLen - 1))}…`;
}

export async function openTaskReceiptInColumnOne(
  vscode: VsCodeApi,
  task: TaskRecord,
  options: { preserveFocus?: boolean } = {},
): Promise<unknown> {
  const visible = findVisibleTaskPath(task);
  const target = visible || task.receipt;
  const uri = vscode.Uri.file(target);
  const openOpts = {
    viewColumn: vscode.ViewColumn.One,
    preview: false,
    preserveFocus: Boolean(options.preserveFocus),
  };
  if (typeof vscode.commands?.executeCommand === 'function') {
    return vscode.commands.executeCommand('vscode.open', uri, openOpts);
  }
  return vscode.window.showTextDocument(uri, openOpts);
}

export async function focusReplyBottomInActiveEditor(
  vscode: VsCodeApi,
  expectedPath?: string,
): Promise<void> {
  const activeTab = vscode.window.tabGroups?.activeTabGroup?.activeTab;
  const viewType = activeTab?.input?.viewType;
  if (viewType === VISUAL_EDITOR_ID && typeof vscode.commands?.executeCommand === 'function') {
    await vscode.commands.executeCommand('markdown.editor.cursorDocumentEnd');
    return;
  }
  const editor = vscode.window.activeTextEditor;
  if (editor) {
    const doc = editor.document;
    const expectedReal = expectedPath ? real(expectedPath) || path.resolve(expectedPath) : '';
    const editorReal = doc.uri.fsPath ? real(doc.uri.fsPath) || path.resolve(doc.uri.fsPath) : '';
    if (!expectedReal || !editorReal || expectedReal === editorReal) {
      const endPos = doc.positionAt(doc.getText().length);
      const range = new vscode.Range(endPos, endPos);
      editor.selection = range;
      editor.revealRange?.(range, vscode.TextEditorRevealType.InCenter);
      return;
    }
  }
  if (typeof vscode.commands?.executeCommand === 'function') {
    try {
      await vscode.commands.executeCommand('cursorBottom');
    } catch {
      // Ignore if active editor does not support cursorBottom.
    }
  }
}

export interface SavedArtifactEntry {
  key: string;
  scheme: string;
  path: string;
}

export interface TaskRightSlot {
  entries: SavedArtifactEntry[];
  activeKey?: string;
}

export interface SplitMismatchState {
  leftTask?: TaskRecord;
  leftFile?: string;
  rightOwner?: TaskRecord;
  rightTabLabel?: string;
  rightUri?: VsUri;
  mismatched: boolean;
}

export interface SplitBindingOptions {
  language: () => string;
  syncMode: () => SplitSyncMode;
  workspaceState?: VsMemento;
  syncDebounceMs?: number;
}

export interface SplitBindingController extends VsDisposable {
  isSyncing(): boolean;
  activeLeftTask(): TaskRecord | undefined;
  activeRightOwner(): TaskRecord | undefined;
  resolveOwnerTask(tabOrUri: VsTab | VsUri | undefined): TaskRecord | undefined;
  recordExplicitOpen(uri: VsUri, taskId: string): void;
  observeTabOpened(tab: VsTab, activeLeftTask: TaskRecord | undefined): void;
  handleLayoutSettled(): Promise<void>;
  handleDocumentChanged(doc: VsTextDocument): Promise<void>;
  handleGuardedSave(): Promise<boolean>;
  alignLeftToRight(): Promise<boolean>;
  transferReplyDraft(
    sourceTask: TaskRecord,
    targetTask: TaskRecord,
    options?: { autoSend?: boolean },
  ): Promise<boolean>;
  getMismatchState(): SplitMismatchState;
  refreshIndicators(): void;
}

interface LinkIndexCache {
  signature: string;
  byFileKey: Map<string, Set<string>>;
  byBasename: Map<string, Set<string>>;
  byTaskId: Map<string, { fileKeys: Set<string>; basenames: Set<string> }>;
}

export function createSplitBinding(
  vscode: VsCodeApi,
  store: TaskStore,
  options: SplitBindingOptions,
): SplitBindingController {
  const syncDebounceMs = options.syncDebounceMs ?? DEFAULT_SYNC_DEBOUNCE_MS;
  const workspaceState = options.workspaceState;

  const explicitBindings = new Map<string, string>();
  const persistedBindings = workspaceState?.get<Array<[string, string]>>(BINDINGS_STATE_KEY);
  if (Array.isArray(persistedBindings)) {
    for (const pair of persistedBindings) {
      if (Array.isArray(pair) && typeof pair[0] === 'string' && typeof pair[1] === 'string') {
        explicitBindings.set(pair[0], pair[1]);
      }
    }
  }

  const taskSlots = new Map<string, TaskRightSlot>();
  const persistedSlots = workspaceState?.get<Record<string, TaskRightSlot>>(SLOTS_STATE_KEY);
  if (persistedSlots && typeof persistedSlots === 'object') {
    for (const [taskId, slot] of Object.entries(persistedSlots)) {
      if (slot && Array.isArray(slot.entries)) {
        taskSlots.set(taskId, {
          entries: slot.entries.filter((e): e is SavedArtifactEntry =>
            Boolean(
              e && typeof e.key === 'string' && typeof e.scheme === 'string' && typeof e.path === 'string',
            ),
          ),
          activeKey: typeof slot.activeKey === 'string' ? slot.activeKey : undefined,
        });
      }
    }
  }

  let linkCache: LinkIndexCache = {
    signature: '',
    byFileKey: new Map(),
    byBasename: new Map(),
    byTaskId: new Map(),
  };

  let syncing = false;
  let syncTimer: ReturnType<typeof setTimeout> | undefined;
  let syncedLeftKey: string | undefined;
  let lastObservedLeftKey: string | undefined;
  let warnedPair = '';
  let acknowledgedPair = '';
  let lastMismatchContext: boolean | undefined;
  let decoratedUris = new Map<string, { uri: VsUri; leftName: string; rightName: string }>();

  const persistBindings = () => {
    if (!workspaceState) return;
    while (explicitBindings.size > MAX_PERSISTED_BINDINGS) {
      const oldest = explicitBindings.keys().next().value;
      if (oldest === undefined) break;
      explicitBindings.delete(oldest);
    }
    Promise.resolve(workspaceState.update(BINDINGS_STATE_KEY, [...explicitBindings.entries()])).catch(
      () => {},
    );
  };

  const persistSlots = () => {
    if (!workspaceState) return;
    while (taskSlots.size > MAX_PERSISTED_SLOTS) {
      const oldest = taskSlots.keys().next().value;
      if (oldest === undefined) break;
      taskSlots.delete(oldest);
    }
    const obj: Record<string, TaskRightSlot> = {};
    for (const [id, slot] of taskSlots) obj[id] = slot;
    Promise.resolve(workspaceState.update(SLOTS_STATE_KEY, obj)).catch(() => {});
  };

  const findTaskById = (taskId: string | undefined): TaskRecord | undefined => {
    if (!taskId) return undefined;
    return store.tasks.find((t) => t.id === taskId);
  };

  const getGroup = (viewColumn: number): VsTabGroup | undefined => {
    const tabGroups = vscode.window.tabGroups;
    if (!tabGroups) return undefined;
    const fromAll = (tabGroups.all || []).find((group) => group.viewColumn === viewColumn);
    if (fromAll) return fromAll;
    if (tabGroups.activeTabGroup?.viewColumn === viewColumn) return tabGroups.activeTabGroup;
    return undefined;
  };

  const isPrimaryUri = (uri: VsUri | undefined): boolean =>
    Boolean(uri && uri.scheme === 'file' && uri.fsPath && pasteContext(uri.fsPath, store));

  const leftPrimaryInfo = (): { key?: string; task?: TaskRecord; file?: string; isNew?: boolean } => {
    const col1 = getGroup(vscode.ViewColumn.One);
    const activeTab = col1?.activeTab;
    const uri = tabUri(activeTab);
    if (uri?.scheme !== 'file' || !uri.fsPath) {
      // Fallback when mock has activeTextEditor without tabGroups.
      const fallback = vscode.window.activeTextEditor?.document?.uri;
      if (fallback?.scheme === 'file' && fallback.fsPath) {
        const ctx = pasteContext(fallback.fsPath, store);
        if (ctx) {
          if ('dir' in ctx && ctx.dir) return { key: ctx.id, task: ctx, file: fallback.fsPath };
          return { key: '__new__', file: fallback.fsPath, isNew: true };
        }
      }
      return {};
    }
    const ctx = pasteContext(uri.fsPath, store);
    if (!ctx) return { file: uri.fsPath };
    if ('dir' in ctx && ctx.dir) return { key: ctx.id, task: ctx, file: uri.fsPath };
    return { key: '__new__', file: uri.fsPath, isNew: true };
  };

  const ensureLinkCache = (): LinkIndexCache => {
    const activeTasks = store.tasks.filter((t) => t.status !== 'closed');
    const sig = activeTasks.map((t) => `${t.id}:${t.updated}:${t.status}`).join('|');
    if (sig === linkCache.signature) return linkCache;

    const byFileKey = new Map<string, Set<string>>();
    const byBasename = new Map<string, Set<string>>();
    const byTaskId = new Map<string, { fileKeys: Set<string>; basenames: Set<string> }>();

    for (const task of activeTasks) {
      let text = '';
      try {
        text = fs.readFileSync(task.receipt, 'utf8');
      } catch {
        continue;
      }
      const taskFiles = new Set<string>();
      const taskBasenames = new Set<string>();
      for (const item of extractReceiptLinks(text)) {
        let parsed: ReturnType<typeof parseLink>;
        try {
          parsed = parseLink(normalizeHref(item.href), task.receipt, store);
        } catch {
          continue;
        }
        if (parsed.kind !== 'file') continue;
        const fKey = `file:${real(parsed.target) || path.resolve(parsed.target)}`;
        taskFiles.add(fKey);
        const base = path.basename(parsed.target).toLowerCase();
        if (base) taskBasenames.add(base);

        let owners = byFileKey.get(fKey);
        if (!owners) {
          owners = new Set();
          byFileKey.set(fKey, owners);
        }
        owners.add(task.id);

        if (base) {
          let baseOwners = byBasename.get(base);
          if (!baseOwners) {
            baseOwners = new Set();
            byBasename.set(base, baseOwners);
          }
          baseOwners.add(task.id);
        }
      }
      byTaskId.set(task.id, { fileKeys: taskFiles, basenames: taskBasenames });
    }

    linkCache = { signature: sig, byFileKey, byBasename, byTaskId };
    return linkCache;
  };

  const isLinkedFromTask = (task: TaskRecord, tabOrUri: VsTab | VsUri): boolean => {
    const cache = ensureLinkCache();
    const entry = cache.byTaskId.get(task.id);
    if (!entry) return false;
    const isUri = 'scheme' in tabOrUri;
    const uri = isUri ? tabOrUri : tabUri(tabOrUri);
    if (uri) {
      if (uri.scheme === 'file' && uri.fsPath) {
        const fKey = normalizeUriKey(uri);
        if (entry.fileKeys.has(fKey)) return true;
      }
      return false;
    }
    const labelText = (!isUri ? tabOrUri.label : '')?.toLowerCase() || '';
    if (!labelText) return false;
    for (const base of entry.basenames) {
      if (labelText === base || labelText.includes(base)) return true;
    }
    return false;
  };

  const resolveOwnerTask = (tabOrUri: VsTab | VsUri | undefined): TaskRecord | undefined => {
    if (!tabOrUri) return undefined;
    const isUri = 'scheme' in tabOrUri;
    const uri = isUri ? tabOrUri : tabUri(tabOrUri);
    if (uri && isPrimaryUri(uri)) return undefined;

    // Tier 1: Deterministic path binding (.inbox/tasks/<id>/...)
    if (uri) {
      const pathTaskId = extractTaskIdFromPath(uri.fsPath || uri.path);
      if (pathTaskId) {
        const owner = findTaskById(pathTaskId);
        if (owner) return owner;
      }
    }

    // Tier 2: Explicit open-provenance binding
    const key = isUri ? normalizeUriKey(tabOrUri) : tabArtifactKey(tabOrUri);
    if (key) {
      const boundId = explicitBindings.get(key);
      if (boundId) {
        const owner = findTaskById(boundId);
        if (owner) return owner;
      }
    }

    // Tier 3: Unique active receipt link fallback
    const cache = ensureLinkCache();
    if (uri && uri.scheme === 'file' && uri.fsPath) {
      const fKey = normalizeUriKey(uri);
      const owners = cache.byFileKey.get(fKey);
      if (owners && owners.size === 1) {
        const onlyId = owners.values().next().value;
        return findTaskById(onlyId);
      }
      return undefined;
    }

    if (!isUri && tabOrUri.label) {
      const lowerLabel = tabOrUri.label.toLowerCase();
      for (const [base, owners] of cache.byBasename) {
        if (owners.size === 1 && (lowerLabel === base || lowerLabel.includes(base))) {
          const onlyId = owners.values().next().value;
          return findTaskById(onlyId);
        }
      }
    }
    return undefined;
  };

  const recordExplicitOpen = (uri: VsUri, taskId: string): void => {
    if (!uri || !taskId || isPrimaryUri(uri)) return;
    const pathOwner = extractTaskIdFromPath(uri.fsPath || uri.path);
    if (pathOwner && pathOwner !== taskId) return;
    const key = normalizeUriKey(uri);
    if (!key) return;
    explicitBindings.delete(key);
    explicitBindings.set(key, taskId);
    persistBindings();
  };

  const observeTabOpened = (tab: VsTab, activeLeft: TaskRecord | undefined): void => {
    if (syncing || !activeLeft) return;
    const uri = tabUri(tab);
    if (uri && isPrimaryUri(uri)) return;
    if (uri) {
      const pathOwner = extractTaskIdFromPath(uri.fsPath || uri.path);
      if (pathOwner) return;
    }
    if (!isLinkedFromTask(activeLeft, tab)) return;
    const key = tabArtifactKey(tab);
    if (!key) return;
    explicitBindings.delete(key);
    explicitBindings.set(key, activeLeft.id);
    persistBindings();
  };

  const getMismatchState = (): SplitMismatchState => {
    const left = leftPrimaryInfo();
    const col2 = getGroup(vscode.ViewColumn.Two);
    const rightTab = col2?.activeTab;
    const rightUri = tabUri(rightTab);
    const rightOwner = resolveOwnerTask(rightTab);
    const mismatched = Boolean(left.task && rightOwner && left.task.id !== rightOwner.id);
    return {
      leftTask: left.task,
      leftFile: left.file,
      rightOwner,
      rightTabLabel:
        rightTab?.label || (rightUri ? path.basename(rightUri.fsPath || rightUri.path) : undefined),
      rightUri,
      mismatched,
    };
  };

  // Status bar + FileDecorationProvider + Context key
  const statusBar: VsStatusBarItem | undefined = vscode.window.createStatusBarItem?.(
    vscode.StatusBarAlignment?.Left ?? 1,
    100,
  );
  const decorationsEmitter = new vscode.EventEmitter<VsUri | VsUri[] | undefined>();
  const decorationRegistration = vscode.window.registerFileDecorationProvider?.({
    onDidChangeFileDecorations: decorationsEmitter.event,
    provideFileDecoration(uri: VsUri): VsFileDecoration | undefined {
      const entry = decoratedUris.get(normalizeUriKey(uri));
      if (!entry) return undefined;
      return {
        badge: '≠',
        color: vscode.ThemeColor ? new vscode.ThemeColor('editorWarning.foreground') : undefined,
        tooltip: formatText(options.language(), 'mismatchDecorationTooltip', {
          left: entry.leftName,
          right: entry.rightName,
        }),
      };
    },
  });

  const setContext = (key: string, value: boolean) => {
    if (typeof vscode.commands?.executeCommand === 'function') {
      Promise.resolve(vscode.commands.executeCommand('setContext', key, value)).catch(() => {});
    }
  };

  const refreshIndicators = () => {
    const state = getMismatchState();
    const lang = options.language();

    if (lastMismatchContext !== state.mismatched) {
      lastMismatchContext = state.mismatched;
      setContext('inbox.splitMismatch', state.mismatched);
    }

    if (!state.mismatched) {
      warnedPair = '';
      acknowledgedPair = '';
    }

    // Update FileDecoration set for all mismatched tabs in Group 2.
    const nextDecorated = new Map<string, { uri: VsUri; leftName: string; rightName: string }>();
    if (state.leftTask) {
      const col2 = getGroup(vscode.ViewColumn.Two);
      const leftName = taskDisplayName(state.leftTask);
      for (const tab of col2?.tabs || []) {
        const uri = tabUri(tab);
        if (!uri) continue;
        const owner = resolveOwnerTask(tab);
        if (owner && owner.id !== state.leftTask.id) {
          nextDecorated.set(normalizeUriKey(uri), {
            uri,
            leftName,
            rightName: taskDisplayName(owner),
          });
        }
      }
    }

    const changedUris: VsUri[] = [];
    for (const [key, prev] of decoratedUris) {
      const next = nextDecorated.get(key);
      if (!next || next.leftName !== prev.leftName || next.rightName !== prev.rightName) {
        changedUris.push(prev.uri);
      }
    }
    for (const [key, next] of nextDecorated) {
      if (!decoratedUris.has(key)) changedUris.push(next.uri);
    }
    decoratedUris = nextDecorated;
    if (changedUris.length > 0) {
      decorationsEmitter.fire(changedUris);
    }

    if (!statusBar) return;
    if (state.mismatched && state.leftTask && state.rightOwner) {
      const leftName = taskDisplayName(state.leftTask, 20);
      const rightName = taskDisplayName(state.rightOwner, 20);
      statusBar.text = formatText(lang, 'mismatchStatusText', { left: leftName, right: rightName });
      statusBar.tooltip = formatText(lang, 'mismatchStatusTooltip', {
        left: taskDisplayName(state.leftTask, 60),
        right: taskDisplayName(state.rightOwner, 60),
      });
      statusBar.backgroundColor = vscode.ThemeColor
        ? new vscode.ThemeColor('statusBarItem.warningBackground')
        : undefined;
      statusBar.command = 'inbox.alignSplitToRight';
      statusBar.show();
      return;
    }

    if (state.leftTask) {
      const name = taskDisplayName(state.leftTask, 28);
      const icon = state.rightOwner ? '$(link)' : '$(inbox)';
      statusBar.text = `${icon} ${name}`;
      statusBar.tooltip = formatText(lang, 'syncedStatusTooltip', {
        task: taskDisplayName(state.leftTask, 60),
        status: state.leftTask.status,
      });
      statusBar.backgroundColor = undefined;
      statusBar.command = 'inbox.switchTask';
      statusBar.show();
      return;
    }

    statusBar.hide();
  };

  const snapshotTaskRightPane = (taskId: string) => {
    const col2 = getGroup(vscode.ViewColumn.Two);
    const entries: SavedArtifactEntry[] = [];
    const seen = new Set<string>();
    let activeKey: string | undefined;
    const activeTab = col2?.activeTab;
    for (const tab of col2?.tabs || []) {
      const owner = resolveOwnerTask(tab);
      if (!owner || owner.id !== taskId) continue;
      const uri = tabUri(tab);
      if (!uri) continue;
      const key = normalizeUriKey(uri);
      if (!key || seen.has(key)) continue;
      seen.add(key);
      entries.push({ key, scheme: uri.scheme, path: uri.fsPath || uri.path });
      if (tab === activeTab) activeKey = key;
    }
    taskSlots.delete(taskId);
    taskSlots.set(taskId, { entries, activeKey: activeKey || entries[0]?.key });
    persistSlots();
  };

  const openSavedEntryInColumnTwo = async (entry: SavedArtifactEntry): Promise<void> => {
    if (entry.scheme === 'inbox-progress' || entry.scheme === 'inbox-view') {
      const uri = vscode.Uri.from({ scheme: entry.scheme, path: entry.path });
      await vscode.window.showTextDocument(uri, {
        viewColumn: vscode.ViewColumn.Two,
        preserveFocus: true,
        preview: true,
      });
      return;
    }
    if (entry.scheme !== 'file' || !fs.existsSync(entry.path)) return;
    const uri = vscode.Uri.file(entry.path);
    const openOpts = { viewColumn: vscode.ViewColumn.Two, preserveFocus: true, preview: false };
    if (typeof vscode.commands?.executeCommand === 'function') {
      await vscode.commands.executeCommand('vscode.open', uri, openOpts);
    } else {
      await vscode.window.showTextDocument(uri, openOpts);
    }
  };

  const isTaskReceiptDirty = (task: TaskRecord | undefined): boolean => {
    if (!task) return false;
    const col1 = getGroup(vscode.ViewColumn.One);
    if (col1?.activeTab?.isDirty) return true;
    const docs = vscode.workspace.textDocuments || [];
    for (const doc of docs) {
      if (doc.uri.scheme !== 'file' || !doc.uri.fsPath) continue;
      if (store.getTask(doc.uri.fsPath)?.id !== task.id) continue;
      if (doc.isDirty) return true;
      if (splitAnswer(doc.getText())?.answer) return true;
    }
    return false;
  };

  const applyLeftSwitchSync = async (targetLeftKey: string | undefined): Promise<void> => {
    const mode = options.syncMode();
    if (mode === 'warn-only') {
      syncedLeftKey = targetLeftKey;
      refreshIndicators();
      return;
    }
    if (syncing) return;

    const prevTaskId = syncedLeftKey && syncedLeftKey !== '__new__' ? syncedLeftKey : undefined;
    const nextTaskId = targetLeftKey && targetLeftKey !== '__new__' ? targetLeftKey : undefined;
    if (syncedLeftKey === targetLeftKey) {
      refreshIndicators();
      return;
    }

    const wasLeftFocused = vscode.window.tabGroups?.activeTabGroup?.viewColumn === vscode.ViewColumn.One;
    syncing = true;
    try {
      if (prevTaskId) {
        snapshotTaskRightPane(prevTaskId);
      }

      const col2 = getGroup(vscode.ViewColumn.Two);
      const tabGroups = vscode.window.tabGroups;

      if (mode === 'task-scoped') {
        const tabsToClose: VsTab[] = [];
        const remainingKeys = new Set<string>();
        for (const tab of col2?.tabs || []) {
          const uri = tabUri(tab);
          const key = normalizeUriKey(uri);
          const owner = resolveOwnerTask(tab);
          if (owner && owner.id !== nextTaskId && !tab.isPinned && !tab.isDirty && uri) {
            tabsToClose.push(tab);
          } else if (key) {
            remainingKeys.add(key);
          }
        }
        for (const tab of tabsToClose) {
          try {
            await tabGroups?.close?.(tab, true);
          } catch {
            // Ignore tabs already closed by the host.
          }
        }

        if (nextTaskId) {
          const slot = taskSlots.get(nextTaskId);
          if (slot && slot.entries.length > 0) {
            const ordered = [...slot.entries].slice(-MAX_RESTORE_TABS);
            // Put active entry last so it becomes the active tab in Group 2.
            if (slot.activeKey) {
              const idx = ordered.findIndex((e) => e.key === slot.activeKey);
              if (idx >= 0) {
                const [active] = ordered.splice(idx, 1);
                if (active) ordered.push(active);
              }
            }
            let reopenedAny = false;
            for (const entry of ordered) {
              const currentRightActiveKey = normalizeUriKey(
                tabUri(getGroup(vscode.ViewColumn.Two)?.activeTab),
              );
              if (
                remainingKeys.has(entry.key) &&
                (entry.key !== slot.activeKey || currentRightActiveKey === entry.key)
              ) {
                continue;
              }
              try {
                await openSavedEntryInColumnTwo(entry);
                reopenedAny = true;
              } catch {
                // Ignore deleted/unopenable historical artifacts.
              }
            }
            if (
              reopenedAny &&
              wasLeftFocused &&
              vscode.window.tabGroups?.activeTabGroup?.viewColumn !== vscode.ViewColumn.One
            ) {
              try {
                await vscode.commands.executeCommand?.('workbench.action.focusFirstEditorGroup');
              } catch {
                // Ignore transient focus race.
              }
            }
          }
        }
      } else if (mode === 'follow-focus') {
        let revealedTarget = false;
        if (nextTaskId) {
          const existing = (col2?.tabs || []).find((tab) => resolveOwnerTask(tab)?.id === nextTaskId);
          const existingUri = tabUri(existing);
          if (existing && existingUri) {
            try {
              await openSavedEntryInColumnTwo({
                key: normalizeUriKey(existingUri),
                scheme: existingUri.scheme,
                path: existingUri.fsPath || existingUri.path,
              });
              revealedTarget = true;
            } catch {
              // Ignore transient open errors.
            }
          }
        }
        if (!revealedTarget) {
          for (const tab of col2?.tabs || []) {
            const owner = resolveOwnerTask(tab);
            if (owner && owner.id !== nextTaskId && tab.isPreview && !tab.isPinned && !tab.isDirty) {
              try {
                await tabGroups?.close?.(tab, true);
              } catch {
                // Ignore closed tabs.
              }
            }
          }
        }
      }

      syncedLeftKey = targetLeftKey;
    } finally {
      syncing = false;
      refreshIndicators();
    }
  };

  const scheduleLeftSync = (targetLeftKey: string | undefined) => {
    if (syncTimer) {
      clearTimeout(syncTimer);
      syncTimer = undefined;
    }
    if (syncDebounceMs <= 0) {
      return applyLeftSwitchSync(targetLeftKey);
    }
    syncTimer = setTimeout(() => {
      syncTimer = undefined;
      void applyLeftSwitchSync(targetLeftKey);
    }, syncDebounceMs);
    return Promise.resolve();
  };

  const handleLayoutSettled = async (): Promise<void> => {
    if (syncing) return;
    const left = leftPrimaryInfo();
    const curLeftKey = left.key;

    // Initialize tracking on first observation without closing existing right-pane tabs.
    if (syncedLeftKey === undefined && lastObservedLeftKey === undefined) {
      syncedLeftKey = curLeftKey;
      lastObservedLeftKey = curLeftKey;
      refreshIndicators();
      return;
    }

    const activeGroup = vscode.window.tabGroups?.activeTabGroup;
    const mode = options.syncMode();

    // Reverse sync in follow-focus mode: focusing a bound artifact on the right pulls left pane along if clean.
    if (mode === 'follow-focus' && activeGroup?.viewColumn === vscode.ViewColumn.Two) {
      const rightOwner = resolveOwnerTask(activeGroup.activeTab);
      if (rightOwner && left.task?.id !== rightOwner.id && !isTaskReceiptDirty(left.task)) {
        syncing = true;
        try {
          await openTaskReceiptInColumnOne(vscode, rightOwner, { preserveFocus: true });
          syncedLeftKey = rightOwner.id;
          lastObservedLeftKey = rightOwner.id;
        } finally {
          syncing = false;
          refreshIndicators();
        }
        return;
      }
    }

    if (curLeftKey !== lastObservedLeftKey) {
      lastObservedLeftKey = curLeftKey;
      refreshIndicators();
      if (syncedLeftKey !== undefined || curLeftKey !== undefined) {
        await scheduleLeftSync(curLeftKey);
      }
      return;
    }

    // Keep current task's slot up to date when user opens/closes artifacts in Group 2.
    if (curLeftKey && curLeftKey !== '__new__' && curLeftKey === syncedLeftKey) {
      snapshotTaskRightPane(curLeftKey);
    }
    refreshIndicators();
  };

  const findOpenReceiptDocument = (task: TaskRecord): VsTextDocument | undefined => {
    for (const doc of vscode.workspace.textDocuments || []) {
      if (doc.uri.scheme !== 'file' || !doc.uri.fsPath) continue;
      if (store.getTask(doc.uri.fsPath)?.id === task.id) return doc;
    }
    return undefined;
  };

  const clearTaskReplyDraft = async (task: TaskRecord): Promise<void> => {
    const doc = findOpenReceiptDocument(task);
    if (!doc) return;
    const text = doc.getText();
    const split = splitAnswer(text);
    if (!split?.answer) return;
    const edit = new vscode.WorkspaceEdit();
    const start = doc.positionAt(split.head.length);
    const end = doc.positionAt(text.length);
    edit.replace(doc.uri, new vscode.Range(start, end), '\n');
    await vscode.workspace.applyEdit(edit);
    await doc.save?.();
  };

  const insertDraftIntoTask = async (task: TaskRecord, draft: string): Promise<void> => {
    const visible = findVisibleTaskPath(task) || task.receipt;
    const uri = vscode.Uri.file(visible);
    await openTaskReceiptInColumnOne(vscode, task, { preserveFocus: false });
    const doc = findOpenReceiptDocument(task) || (await vscode.workspace.openTextDocument(uri));
    const text = doc.getText();
    const edit = new vscode.WorkspaceEdit();
    const split = splitAnswer(text);
    if (split) {
      const prefix = split.answer ? '\n\n' : text.endsWith('\n') ? '\n' : '\n\n';
      edit.insert(doc.uri, doc.positionAt(text.length), `${prefix}${draft}\n`);
    } else {
      const prefix = text.endsWith('\n') ? '\n' : '\n\n';
      edit.insert(doc.uri, doc.positionAt(text.length), `${prefix}${draft}\n`);
    }
    await vscode.workspace.applyEdit(edit);
    await focusReplyBottomInActiveEditor(vscode, doc.uri.fsPath);
  };

  const transferReplyDraft = async (
    sourceTask: TaskRecord,
    targetTask: TaskRecord,
    transferOpts: { autoSend?: boolean } = {},
  ): Promise<boolean> => {
    const doc = findOpenReceiptDocument(sourceTask);
    const text = doc
      ? doc.getText()
      : fs.existsSync(sourceTask.receipt)
        ? fs.readFileSync(sourceTask.receipt, 'utf8')
        : '';
    const split = splitAnswer(text);
    const draft = split?.answer || '';
    const lang = options.language();

    if (!draft) {
      await openTaskReceiptInColumnOne(vscode, targetTask, { preserveFocus: false });
      return true;
    }

    if (transferOpts.autoSend) {
      try {
        submitReply(targetTask, draft);
        await clearTaskReplyDraft(sourceTask);
        await openTaskReceiptInColumnOne(vscode, targetTask, { preserveFocus: false });
        vscode.window.showInformationMessage(
          formatText(lang, 'mismatchSentToRight', {
            left: taskDisplayName(sourceTask, 40),
            right: taskDisplayName(targetTask, 40),
          }),
        );
        return true;
      } catch {
        // Fall back to non-destructive draft move if target already has a pending reply.
      }
    }

    await clearTaskReplyDraft(sourceTask);
    await insertDraftIntoTask(targetTask, draft);
    vscode.window.showInformationMessage(
      formatText(lang, 'mismatchMovedDraft', { right: taskDisplayName(targetTask, 40) }),
    );
    return true;
  };

  const alignLeftToRight = async (): Promise<boolean> => {
    const state = getMismatchState();
    const lang = options.language();
    if (!state.rightOwner) {
      vscode.window.showInformationMessage(label(lang, 'mismatchNoRightOwner'));
      return false;
    }
    if (state.leftTask?.id === state.rightOwner.id) {
      vscode.window.showInformationMessage(label(lang, 'mismatchAlreadyAligned'));
      return false;
    }
    await openTaskReceiptInColumnOne(vscode, state.rightOwner, { preserveFocus: false });
    return true;
  };

  const handleDocumentChanged = async (doc: VsTextDocument): Promise<void> => {
    if (doc.uri.scheme !== 'file' || !doc.uri.fsPath) return;
    const state = getMismatchState();
    if (!state.mismatched || !state.leftTask || !state.rightOwner) return;
    if (store.getTask(doc.uri.fsPath)?.id !== state.leftTask.id) return;
    const answer = splitAnswer(doc.getText())?.answer;
    if (!answer) return;

    const pairKey = `${state.leftTask.id}::${state.rightOwner.id}`;
    if (warnedPair === pairKey || acknowledgedPair === pairKey) return;
    warnedPair = pairKey;

    if (typeof vscode.window.showWarningMessage !== 'function') return;
    const lang = options.language();
    const leftName = taskDisplayName(state.leftTask, 32);
    const rightName = taskDisplayName(state.rightOwner, 32);
    const moveBtn = formatText(lang, 'mismatchMoveDraft', { right: rightName });
    const keepBtn = formatText(lang, 'mismatchKeepCurrent', { left: leftName });
    const picked = await vscode.window.showWarningMessage(
      formatText(lang, 'mismatchTypingWarning', { left: leftName, right: rightName }),
      moveBtn,
      keepBtn,
    );
    if (picked === moveBtn) {
      await transferReplyDraft(state.leftTask, state.rightOwner, { autoSend: false });
    } else if (picked === keepBtn) {
      acknowledgedPair = pairKey;
    }
  };

  const handleGuardedSave = async (): Promise<boolean> => {
    const passThrough = async () => {
      await vscode.commands.executeCommand?.('workbench.action.files.save');
      return true;
    };

    const state = getMismatchState();
    if (!state.mismatched || !state.leftTask || !state.rightOwner) return passThrough();

    const pairKey = `${state.leftTask.id}::${state.rightOwner.id}`;
    if (acknowledgedPair === pairKey) return passThrough();

    const doc = findOpenReceiptDocument(state.leftTask);
    const text = doc ? doc.getText() : '';
    const answer = splitAnswer(text)?.answer;
    if (!answer) return passThrough();

    if (typeof vscode.window.showWarningMessage !== 'function') return passThrough();
    const lang = options.language();
    const leftName = taskDisplayName(state.leftTask, 32);
    const rightName = taskDisplayName(state.rightOwner, 32);
    const moveAndSendBtn = formatText(lang, 'mismatchMoveAndSend', { right: rightName });
    const sendCurrentBtn = formatText(lang, 'mismatchSendCurrent', { left: leftName });

    const picked = await vscode.window.showWarningMessage(
      formatText(lang, 'mismatchSaveWarning', { left: leftName, right: rightName }),
      { modal: true },
      moveAndSendBtn,
      sendCurrentBtn,
    );
    if (picked === moveAndSendBtn) {
      await transferReplyDraft(state.leftTask, state.rightOwner, { autoSend: true });
      return true;
    }
    if (picked === sendCurrentBtn) {
      acknowledgedPair = pairKey;
      return passThrough();
    }
    return false;
  };

  const docChangeSubscription = vscode.workspace.onDidChangeTextDocument?.((event) => {
    if (event?.document) void handleDocumentChanged(event.document);
  });

  refreshIndicators();

  return {
    isSyncing: () => syncing,
    activeLeftTask: () => leftPrimaryInfo().task,
    activeRightOwner: () => getMismatchState().rightOwner,
    resolveOwnerTask,
    recordExplicitOpen,
    observeTabOpened,
    handleLayoutSettled,
    handleDocumentChanged,
    handleGuardedSave,
    alignLeftToRight,
    transferReplyDraft,
    getMismatchState,
    refreshIndicators,
    dispose() {
      if (syncTimer) {
        clearTimeout(syncTimer);
        syncTimer = undefined;
      }
      docChangeSubscription?.dispose();
      decorationRegistration?.dispose();
      decorationsEmitter.dispose();
      statusBar?.dispose();
    },
  };
}
