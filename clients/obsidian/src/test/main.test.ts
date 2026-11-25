import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { expect, test, vi } from 'vitest';

const state = vi.hoisted(() => ({ locale: 'en' }));

vi.mock('obsidian', () => ({
  Plugin: class {},
  ItemView: class {},
  Modal: class {},
  PluginSettingTab: class {},
  Setting: class {},
  MarkdownRenderer: {},
  Notice: class {},
  moment: { locale: () => state.locale },
}));

vi.mock('electron', () => ({
  shell: { openPath: async () => '', openExternal: async () => {} },
}));

import {
  InboxObsidianPlugin,
  NewTaskModal,
  ReceiptView,
  shouldHandleLink,
  tidyRoots,
  vaultFile,
} from '../main.ts';

const thisFile = fileURLToPath(import.meta.url);

test('vault file routing stays inside the selected vault', () => {
  const root = path.join(process.cwd(), 'some-vault');
  const file = { extension: 'md' };
  const app: any = {
    vault: {
      adapter: { getBasePath: () => root },
      getAbstractFileByPath: (name: string) => (name === 'notes/work.md' ? file : null),
    },
  };
  expect(vaultFile(app, path.join(root, 'notes/work.md'))).toBe(file);
  expect(vaultFile(app, path.join(root, '../outside.md'))).toBeNull();
  expect(vaultFile(app, path.join(root, 'notes/missing.md'))).toBeNull();
});

test('configured workspace roots expand home and deduplicate', () => {
  const roots = tidyRoots(['~/inbox', '~/inbox', '', '/tmp/example']);
  expect(roots).toHaveLength(2);
  expect(roots[0]).toBe(path.join(os.homedir(), 'inbox'));
});

test('protocol links open within Inbox and wiki links stay with Obsidian', () => {
  const normal = { classList: { contains: () => false } };
  const wiki = { classList: { contains: (name: string) => name === 'internal-link' } };
  expect(shouldHandleLink(normal, '#result')).toBe(false);
  expect(shouldHandleLink(wiki, 'another-note')).toBe(false);
  expect(shouldHandleLink(normal, 'file:///workspace/example/artifact.md#L10')).toBe(true);
  expect(shouldHandleLink(normal, '../artifact.md')).toBe(true);
  expect(
    shouldHandleLink(wiki, 'attachments/file.txt', '/inbox/tasks/task/receipt.md', {
      getTask: () => undefined,
    }),
  ).toBe(true);
  expect(shouldHandleLink(wiki, path.basename(thisFile), thisFile, { getTask: () => undefined })).toBe(true);
});

test('task navigation remembers the previous task once and background refresh does not add history', async () => {
  const first: any = { key: 'first' };
  const second: any = { key: 'second' };
  const view = Object.create(ReceiptView.prototype) as any;
  view.taskKey = '';
  view.history = [];
  view.render = async () => {};
  view.plugin = {
    store: { getTask: (key: string) => (key === 'first' ? first : key === 'second' ? second : undefined) },
    openTask: async (task: any, options: { rememberHistory?: boolean }) => {
      await view.show(task, options.rememberHistory);
      return true;
    },
  };
  await view.show(first);
  await view.show(second);
  await view.show(second);
  await view.refreshContent();
  expect(view.history).toEqual(['first']);
  await view.goBack();
  expect(view.taskKey).toBe('first');
  expect(view.history).toEqual([]);
});

test('native tab change cancels a pending receipt open before it can steal focus', async () => {
  let finishOpen!: () => void;
  const pending = new Promise<void>((resolve) => {
    finishOpen = resolve;
  });
  const task: any = { key: 'task-1', id: 'task-1', workspace: { kind: 'inbox' } };
  const target: any = { setViewState: () => pending };
  const unrelated: any = {};
  const focused: any[] = [];
  const instance = Object.create(InboxObsidianPlugin.prototype) as any;
  instance.activeRequest = 0;
  instance.internalNavigationDepth = 0;
  instance.intentLeaf = null;
  instance.store = { getTask: () => task };
  instance.app = {
    workspace: {
      activeLeaf: unrelated,
      getLeavesOfType: () => [],
      getLeaf: () => target,
      setActiveLeaf: (leaf: any) => focused.push(leaf),
    },
  };
  const opening = instance.openTask(task);
  instance.cancelOnLeafChange(unrelated);
  finishOpen();
  await opening;
  expect(focused).toEqual([]);
});

test('native tab change during artifact open leaves the new tab active', async () => {
  let finishOpen!: () => void;
  const pending = new Promise<void>((resolve) => {
    finishOpen = resolve;
  });
  const source: any = { view: { taskKey: 'task-1' } };
  const other: any = {};
  let openOptions: any;
  const target: any = {
    parent: {},
    openFile: (_file: unknown, options: any) => {
      openOptions = options;
      return pending;
    },
  };
  const focused: any[] = [];
  const instance = Object.create(InboxObsidianPlugin.prototype) as any;
  instance.activeRequest = 0;
  instance.internalNavigationDepth = 0;
  instance.intentLeaf = null;
  instance.store = { getTask: () => undefined };
  instance.app = {
    vault: {
      adapter: { getBasePath: () => path.dirname(thisFile) },
      getAbstractFileByPath: () => ({ extension: 'ts', path: path.basename(thisFile) }),
    },
    workspace: {
      activeLeaf: source,
      getLeavesOfType: () => [],
      getLeaf: () => target,
      setActiveLeaf: (leaf: any) => focused.push(leaf),
    },
  };
  const opening = instance.openFile(thisFile, 3, source);
  instance.app.workspace.activeLeaf = other;
  instance.cancelOnLeafChange(other);
  finishOpen();
  await opening;
  expect(focused).toEqual([]);
  expect(openOptions.eState).toEqual({ line: 2 });
});

test('unloading waits until the latest draft is persisted', async () => {
  let finishSave!: () => void;
  const saved = new Promise<void>((resolve) => {
    finishSave = resolve;
  });
  const instance = Object.create(InboxObsidianPlugin.prototype) as any;
  instance.saveQueue = Promise.resolve();
  instance.settings = { workspaceRoots: [], drafts: { 'task-1': 'draft' } };
  instance.saveData = () => saved;
  let completed = false;
  const unloading = instance.onunload().then(() => {
    completed = true;
  });
  await Promise.resolve();
  expect(completed).toBe(false);
  finishSave();
  await unloading;
  expect(completed).toBe(true);
});

test('new task keeps long pasted text in memory and submits it with that request', () => {
  function element(tag = ''): any {
    return {
      tag,
      children: [] as any[],
      value: '',
      events: {} as Record<string, (ev: any) => void>,
      isConnected: true,
      empty() {
        this.children = [];
      },
      createEl(name: string, props: any = {}) {
        const child = element(name);
        child.text = props.text;
        child.value = props.value || '';
        this.children.push(child);
        return child;
      },
      createDiv() {
        return this.createEl('div');
      },
      createSpan(props: any) {
        return this.createEl('span', props);
      },
      addEventListener(name: string, callback: (ev: any) => void) {
        this.events[name] = callback;
      },
    };
  }
  const captured: any[] = [];
  const fakeSubmit = ((...args: any[]) => {
    captured.push(args);
    return { state: 'written', path: '/inbox/inbox/request-1.md', id: '1' };
  }) as any;
  const workspace = { kind: 'inbox' as const, root: '/inbox', label: 'Inbox' };
  const modal = new NewTaskModal(
    {} as any,
    { store: { workspaces: [workspace] } as any, refresh: async () => {} },
    fakeSubmit,
  );
  modal.contentEl = element();
  modal.close = () => {};
  modal.onOpen();
  const select = (modal.contentEl as any).children.find((child: any) => child.tag === 'select');
  select.value = workspace.root;
  const input = (modal.contentEl as any).children.find((child: any) => child.tag === 'textarea');
  const button = (modal.contentEl as any).children.find((child: any) => child.tag === 'button');
  const longText = 'a'.repeat(101);
  input.events.paste({ clipboardData: { files: [], getData: () => longText }, preventDefault() {} });
  expect(modal.attachments).toHaveLength(1);
  expect(modal.attachments[0]?.bytes.toString('utf8')).toBe(longText);
  input.value = 'Please review this long text';
  button.onclick();
  expect(captured).toHaveLength(1);
  expect(captured[0][0]).toBe(workspace);
  expect(captured[0][2].attachments[0].bytes.toString('utf8')).toBe(longText);
});

test('localized view labels follow Obsidian language', () => {
  const view = Object.create(ReceiptView.prototype) as any;
  view.taskKey = '';
  state.locale = 'en';
  expect(view.getDisplayText()).toBe('Inbox receipt');
  state.locale = 'zh-cn';
  expect(view.getDisplayText()).toBe('Inbox 回执');
  state.locale = 'en';
});

test('workspace discovery includes a Vault-local path and an external configured path', () => {
  const instance = Object.create(InboxObsidianPlugin.prototype) as any;
  instance.settings = { workspaceRoots: ['/external/inbox'] };
  instance.app = { vault: { adapter: { getBasePath: () => '/vault' } } };
  expect(instance.workspaceRoots()).toEqual(['/external/inbox', '/vault', path.join(os.homedir(), 'inbox')]);
});
