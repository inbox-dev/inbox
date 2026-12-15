import type { TaskRecord, TaskStore } from '../../sdk/src/index.ts';
import type { SplitBindingController } from './binding.ts';
import { pasteContext } from './paste.ts';
import type { VsCodeApi, VsDisposable, VsTab, VsTabChangeEvent, VsUri } from './vscode-types.ts';

const RECENT_OPEN_TTL_MS = 2500;
const EXTERNAL_OPEN_TTL_MS = 800;

export interface ExternalOpenController {
  shouldHandle(filePath: string): boolean;
  handle(uri: VsUri): Promise<unknown> | unknown;
}

export interface SplitLayoutOptions {
  external?: ExternalOpenController;
  binding?: SplitBindingController;
}

function tabUri(tab: VsTab | undefined): VsUri | undefined {
  const input = tab?.input as { uri?: VsUri; modified?: VsUri } | undefined;
  return input?.uri ?? input?.modified;
}

function isPlainTextTab(vscode: VsCodeApi, tab: VsTab | undefined): boolean {
  const input = tab?.input as { uri?: VsUri; viewType?: string; modified?: VsUri } | undefined;
  if (!input?.uri) return false;
  if (typeof vscode.TabInputText === 'function') {
    return input instanceof vscode.TabInputText;
  }
  return !input.viewType && !input.modified;
}

function tabKey(uri: VsUri | undefined): string {
  if (!uri) return '';
  return `${uri.scheme}:${uri.fsPath || uri.path}`;
}

function isRoutableArtifactScheme(scheme: string): boolean {
  return scheme === 'file' || scheme === 'inbox-progress' || scheme === 'inbox-view';
}

export function isInboxPrimaryDocument(file: string | undefined, store: TaskStore): boolean {
  return Boolean(file && pasteContext(file, store));
}

function isInboxSecondaryUri(uri: VsUri, store: TaskStore): boolean {
  if (uri.scheme === 'inbox-progress' || uri.scheme === 'inbox-view') return true;
  if (uri.scheme !== 'file' || !uri.fsPath) return false;
  if (isInboxPrimaryDocument(uri.fsPath, store)) return false;
  return Boolean(store.workspaceFor(uri.fsPath));
}

export interface SplitLayoutController extends VsDisposable {
  handleChange(event?: VsTabChangeEvent): Promise<void>;
}

export function createSplitLayout(
  vscode: VsCodeApi,
  store: TaskStore,
  options: SplitLayoutOptions = {},
): SplitLayoutController {
  const tabGroups = vscode.window.tabGroups;
  if (!tabGroups || typeof vscode.commands?.executeCommand !== 'function') {
    return {
      async handleChange() {},
      dispose() {},
    };
  }

  let inflight: Promise<void> | undefined;
  let pending = false;
  let lastColOnePrimary = false;
  const recentlyOpened = new Map<string, number>();
  const recentExternalOpens = new Map<string, number>();
  const draggedToColOne = new Set<string>();
  const knownTabKeys = new Set<string>();
  const pendingExternalTabs: Array<{ tab: VsTab; uri: VsUri; key: string; launch: boolean }> = [];

  for (const group of tabGroups.all || []) {
    for (const tab of group.tabs || []) {
      const key = tabKey(tabUri(tab));
      if (key) knownTabKeys.add(key);
    }
  }

  const pruneRecentlyOpened = (now: number) => {
    for (const [key, at] of recentlyOpened) {
      if (now - at > RECENT_OPEN_TTL_MS) recentlyOpened.delete(key);
    }
    for (const [key, at] of recentExternalOpens) {
      if (now - at > EXTERNAL_OPEN_TTL_MS) recentExternalOpens.delete(key);
    }
  };

  const colOneHasPrimary = (excludeKey: string): boolean => {
    const first =
      (tabGroups.all || []).find((group) => group.viewColumn === vscode.ViewColumn.One) ||
      (tabGroups.activeTabGroup?.viewColumn === vscode.ViewColumn.One ? tabGroups.activeTabGroup : undefined);
    const tabs = first?.tabs || [];
    return tabs.some((candidate) => {
      const uri = tabUri(candidate);
      if (!uri || tabKey(uri) === excludeKey) return false;
      return uri.scheme === 'file' && isInboxPrimaryDocument(uri.fsPath, store);
    });
  };

  const hasSecondGroup = (): boolean => {
    const groups = tabGroups.all || [];
    return groups.length >= 2 || groups.some((group) => group.viewColumn === vscode.ViewColumn.Two);
  };

  const recordEvent = (event: VsTabChangeEvent | undefined, now: number) => {
    if (!event) return;
    const activeLeftBefore: TaskRecord | undefined = options.binding?.activeLeftTask();
    const closedKeys = new Set(
      (event.closed || []).map((tab) => tabKey(tabUri(tab))).filter((k) => Boolean(k)),
    );
    const closedPrimaryInEvent = (event.closed || []).some((tab) => {
      const uri = tabUri(tab);
      return Boolean(uri && uri.scheme === 'file' && isInboxPrimaryDocument(uri.fsPath, store));
    });
    const openedKeys = new Set<string>();
    const externalCandidates: VsTab[] = [];
    for (const tab of event.opened || []) {
      const uri = tabUri(tab);
      const key = tabKey(uri);
      if (!uri || !key) continue;
      openedKeys.add(key);
      // A same-URI close + open in one event indicates a manual drag between groups.
      if (closedKeys.has(key)) {
        recentlyOpened.delete(key);
        draggedToColOne.add(key);
        knownTabKeys.add(key);
        continue;
      }
      draggedToColOne.delete(key);
      externalCandidates.push(tab);
    }
    for (const tab of event.changed || []) {
      const uri = tabUri(tab);
      const key = tabKey(uri);
      if (!uri || !key || openedKeys.has(key) || knownTabKeys.has(key)) continue;
      externalCandidates.push(tab);
    }

    const interceptedKeys = new Set<string>();
    if (options.external) {
      for (const tab of externalCandidates) {
        const uri = tabUri(tab);
        const key = tabKey(uri);
        if (!uri || !key || uri.scheme !== 'file' || !uri.fsPath) continue;
        if (!isPlainTextTab(vscode, tab)) continue;
        if (!options.external.shouldHandle(uri.fsPath)) continue;
        const inInboxContext =
          Boolean(store.workspaceFor(uri.fsPath)) || colOneHasPrimary(key) || closedPrimaryInEvent;
        if (!inInboxContext) continue;
        const launch = !recentExternalOpens.has(key);
        if (launch) recentExternalOpens.set(key, now);
        interceptedKeys.add(key);
        recentlyOpened.delete(key);
        pendingExternalTabs.push({ tab, uri, key, launch });
      }
    }

    for (const tab of event.opened || []) {
      const uri = tabUri(tab);
      const key = tabKey(uri);
      if (key && (closedKeys.has(key) || interceptedKeys.has(key))) continue;
      if (options.binding && !options.binding.isSyncing()) {
        options.binding.observeTabOpened(tab, activeLeftBefore);
      }
      if (!uri || !key) continue;
      knownTabKeys.add(key);
      if (!isRoutableArtifactScheme(uri.scheme)) continue;
      recentlyOpened.set(key, now);
    }
    for (const tab of event.changed || []) {
      const key = tabKey(tabUri(tab));
      if (key && !interceptedKeys.has(key)) knownTabKeys.add(key);
    }
    for (const key of closedKeys) {
      if (!openedKeys.has(key)) {
        recentlyOpened.delete(key);
        draggedToColOne.delete(key);
        knownTabKeys.delete(key);
      }
    }
  };

  const drainExternalTabs = async (): Promise<void> => {
    while (pendingExternalTabs.length > 0) {
      const item = pendingExternalTabs.shift();
      if (!item) continue;
      try {
        await tabGroups.close?.(item.tab, true);
      } catch {
        // Ignore if the tab was already closed by the user or host.
      }
      knownTabKeys.delete(item.key);
      if (!item.launch) continue;
      try {
        await options.external?.handle(item.uri);
      } catch {
        // Error reporting is delegated to the external handler.
      }
    }
  };

  const routeActiveTab = async (): Promise<void> => {
    if (options.binding?.isSyncing()) return;
    const group = tabGroups.activeTabGroup;
    const tab = group?.activeTab;
    const uri = tabUri(tab);
    const key = tabKey(uri);
    if (!group || !tab || !uri || !key) return;
    if (recentExternalOpens.has(key)) return;

    const primary = uri.scheme === 'file' && isInboxPrimaryDocument(uri.fsPath, store);
    if (primary) {
      recentlyOpened.delete(key);
      draggedToColOne.delete(key);
      try {
        if (tab.isPreview) {
          await vscode.commands.executeCommand?.('workbench.action.keepEditor');
        }
        if (group.viewColumn !== vscode.ViewColumn.One) {
          await vscode.commands.executeCommand?.('moveActiveEditor', {
            to: 'position',
            by: 'group',
            value: vscode.ViewColumn.One,
          });
        }
        lastColOnePrimary = true;
      } catch {
        // Ignore transient tab-race errors when user switches tabs mid-navigation.
      }
      return;
    }

    if (group.viewColumn !== vscode.ViewColumn.One) return;
    if (!isRoutableArtifactScheme(uri.scheme)) {
      lastColOnePrimary = false;
      return;
    }

    if (draggedToColOne.has(key)) {
      lastColOnePrimary = false;
      return;
    }

    const wasJustOpened = recentlyOpened.has(key);
    if (wasJustOpened) recentlyOpened.delete(key);

    const secondaryInbox = isInboxSecondaryUri(uri, store);
    if (!wasJustOpened && !secondaryInbox) {
      lastColOnePrimary = false;
      return;
    }

    if (!lastColOnePrimary && !colOneHasPrimary(key)) {
      lastColOnePrimary = false;
      return;
    }

    try {
      if (hasSecondGroup()) {
        await vscode.commands.executeCommand?.('moveActiveEditor', {
          to: 'position',
          by: 'group',
          value: vscode.ViewColumn.Two,
        });
      } else {
        await vscode.commands.executeCommand?.('workbench.action.moveEditorToRightGroup');
      }
    } catch {
      // Ignore transient tab-race errors when user closes or moves the tab.
    }
  };

  const handleChange = async (event?: VsTabChangeEvent): Promise<void> => {
    const now = Date.now();
    pruneRecentlyOpened(now);
    recordEvent(event, now);
    pending = true;
    if (inflight) {
      await inflight;
      return;
    }
    inflight = (async () => {
      try {
        while (pending) {
          pending = false;
          await drainExternalTabs();
          await routeActiveTab();
          if (options.binding && !options.binding.isSyncing()) {
            await options.binding.handleLayoutSettled();
          }
        }
      } finally {
        inflight = undefined;
      }
    })();
    await inflight;
  };

  const subscriptions: VsDisposable[] = [];
  if (typeof tabGroups.onDidChangeTabs === 'function') {
    subscriptions.push(
      tabGroups.onDidChangeTabs((event) => {
        void handleChange(event);
      }),
    );
  }
  if (typeof tabGroups.onDidChangeTabGroups === 'function') {
    subscriptions.push(
      tabGroups.onDidChangeTabGroups(() => {
        void handleChange();
      }),
    );
  }
  void handleChange();

  return {
    handleChange,
    dispose() {
      recentlyOpened.clear();
      recentExternalOpens.clear();
      draggedToColOne.clear();
      knownTabKeys.clear();
      pendingExternalTabs.length = 0;
      for (const subscription of subscriptions) subscription.dispose();
    },
  };
}
