import type { TaskStore } from '../../sdk/src/index.ts';
import { pasteContext } from './paste.ts';
import type { VsCodeApi, VsDisposable, VsTab, VsTabChangeEvent, VsUri } from './vscode-types.ts';

const RECENT_OPEN_TTL_MS = 2500;

function tabUri(tab: VsTab | undefined): VsUri | undefined {
  const input = tab?.input as { uri?: VsUri; modified?: VsUri } | undefined;
  return input?.uri ?? input?.modified;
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

export function createSplitLayout(vscode: VsCodeApi, store: TaskStore): SplitLayoutController {
  const tabGroups = vscode.window.tabGroups;
  if (!tabGroups || typeof vscode.commands?.executeCommand !== 'function') {
    return {
      async handleChange() {},
      dispose() {},
    };
  }

  let routing = false;
  let pending = false;
  let lastColOnePrimary = false;
  const recentlyOpened = new Map<string, number>();
  const draggedToColOne = new Set<string>();

  const pruneRecentlyOpened = (now: number) => {
    for (const [key, at] of recentlyOpened) {
      if (now - at > RECENT_OPEN_TTL_MS) recentlyOpened.delete(key);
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
    const closedKeys = new Set(
      (event.closed || []).map((tab) => tabKey(tabUri(tab))).filter((k) => Boolean(k)),
    );
    const openedKeys = new Set<string>();
    for (const tab of event.opened || []) {
      const uri = tabUri(tab);
      const key = tabKey(uri);
      if (!uri || !key || !isRoutableArtifactScheme(uri.scheme)) continue;
      openedKeys.add(key);
      // A same-URI close + open in one event indicates a manual drag between groups.
      if (closedKeys.has(key)) {
        recentlyOpened.delete(key);
        draggedToColOne.add(key);
        continue;
      }
      draggedToColOne.delete(key);
      recentlyOpened.set(key, now);
    }
    for (const key of closedKeys) {
      if (!openedKeys.has(key)) {
        recentlyOpened.delete(key);
        draggedToColOne.delete(key);
      }
    }
  };

  const routeActiveTab = async (): Promise<void> => {
    const group = tabGroups.activeTabGroup;
    const tab = group?.activeTab;
    const uri = tabUri(tab);
    const key = tabKey(uri);
    if (!group || !tab || !uri || !key) return;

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
      await vscode.commands.executeCommand?.('workbench.action.focusFirstEditorGroup');
    } catch {
      // Ignore transient tab-race errors when user closes or moves the tab.
    }
  };

  const handleChange = async (event?: VsTabChangeEvent): Promise<void> => {
    const now = Date.now();
    pruneRecentlyOpened(now);
    recordEvent(event, now);
    pending = true;
    if (routing) return;
    routing = true;
    try {
      while (pending) {
        pending = false;
        await routeActiveTab();
      }
    } finally {
      routing = false;
    }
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
      draggedToColOne.clear();
      for (const subscription of subscriptions) subscription.dispose();
    },
  };
}
