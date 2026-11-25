'use strict';

const { pasteContext } = require('./paste');

const RECENT_OPEN_TTL_MS = 1500;

function tabUri(tab) {
  return tab?.input?.uri;
}

function isRoutableArtifactScheme(scheme) {
  return scheme === 'file' || scheme === 'inbox-progress';
}

function isInboxPrimaryDocument(file, store) {
  return Boolean(file && pasteContext(file, store));
}

function createSplitLayout(vscode, store) {
  const tabGroups = vscode.window.tabGroups;
  if (!tabGroups || typeof vscode.commands?.executeCommand !== 'function') {
    return { dispose() {} };
  }

  let routing = false;
  let lastColOnePrimary = false;
  const recentlyOpened = new Map();

  const pruneRecentlyOpened = now => {
    for (const [tab, at] of recentlyOpened) {
      if (now - at > RECENT_OPEN_TTL_MS) recentlyOpened.delete(tab);
    }
  };

  const colOneHasPrimary = (excludeTab) => {
    const first = (tabGroups.all || []).find(group => group.viewColumn === vscode.ViewColumn.One)
      || (tabGroups.activeTabGroup?.viewColumn === vscode.ViewColumn.One ? tabGroups.activeTabGroup : undefined);
    const tabs = first?.tabs || [];
    return tabs.some(candidate => {
      if (candidate === excludeTab) return false;
      const uri = tabUri(candidate);
      return uri?.scheme === 'file' && isInboxPrimaryDocument(uri.fsPath, store);
    });
  };

  const hasSecondGroup = () => {
    const groups = tabGroups.all || [];
    return groups.length >= 2 || groups.some(group => group.viewColumn === vscode.ViewColumn.Two);
  };

  const handleChange = async (event) => {
    if (routing) return;
    const now = Date.now();
    pruneRecentlyOpened(now);

    if (event) {
      const closedPaths = new Set(
        (event.closed || [])
          .map(tab => tabUri(tab)?.fsPath)
          .filter(Boolean),
      );
      for (const tab of event.opened || []) {
        const uri = tabUri(tab);
        if (!uri || !isRoutableArtifactScheme(uri.scheme)) continue;
        // A same-URI close + open in one event indicates a manual drag between groups.
        if (uri.fsPath && closedPaths.has(uri.fsPath)) continue;
        recentlyOpened.set(tab, now);
      }
      for (const tab of event.closed || []) {
        recentlyOpened.delete(tab);
      }
    }

    const group = tabGroups.activeTabGroup;
    const tab = group?.activeTab;
    const uri = tabUri(tab);
    if (!group || !tab || !uri) return;

    const primary = uri.scheme === 'file' && isInboxPrimaryDocument(uri.fsPath, store);
    if (primary) {
      recentlyOpened.delete(tab);
      routing = true;
      try {
        if (group.viewColumn !== vscode.ViewColumn.One) {
          await vscode.commands.executeCommand('moveActiveEditor', {
            to: 'position',
            by: 'group',
            value: vscode.ViewColumn.One,
          });
        }
        if (tab.isPreview) {
          await vscode.commands.executeCommand('workbench.action.keepEditor');
        }
        lastColOnePrimary = true;
      } catch {
        // Ignore transient tab-race errors when user switches tabs mid-navigation.
      } finally {
        routing = false;
      }
      return;
    }

    if (group.viewColumn !== vscode.ViewColumn.One) return;

    const wasJustOpened = recentlyOpened.has(tab);
    if (wasJustOpened) recentlyOpened.delete(tab);

    if (!wasJustOpened || !isRoutableArtifactScheme(uri.scheme)) {
      lastColOnePrimary = false;
      return;
    }

    if (!lastColOnePrimary && !colOneHasPrimary(tab)) return;

    routing = true;
    try {
      if (hasSecondGroup()) {
        await vscode.commands.executeCommand('moveActiveEditor', {
          to: 'position',
          by: 'group',
          value: vscode.ViewColumn.Two,
        });
      } else {
        await vscode.commands.executeCommand('workbench.action.moveEditorToRightGroup');
      }
      await vscode.commands.executeCommand('workbench.action.focusFirstEditorGroup');
    } catch {
      // Ignore transient tab-race errors when user closes or moves the tab.
    } finally {
      routing = false;
    }
  };

  const subscriptions = [];
  if (typeof tabGroups.onDidChangeTabs === 'function') {
    subscriptions.push(tabGroups.onDidChangeTabs(event => { void handleChange(event); }));
  }
  if (typeof tabGroups.onDidChangeTabGroups === 'function') {
    subscriptions.push(tabGroups.onDidChangeTabGroups(() => { void handleChange(); }));
  }
  void handleChange();

  return {
    handleChange,
    dispose() {
      recentlyOpened.clear();
      for (const subscription of subscriptions) subscription.dispose();
    },
  };
}

module.exports = { createSplitLayout, isInboxPrimaryDocument };
