'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const Module = require('node:module');
const path = require('node:path');

let locale = 'en';
const originalLoad = Module._load;
Module._load = function (name, ...rest) {
  if (name === 'obsidian') return { Plugin: class {}, ItemView: class {}, Modal: class {}, PluginSettingTab: class {}, Setting: class {}, MarkdownRenderer: {}, Notice: class {}, moment: {locale: () => locale} };
  if (name === 'electron') return { shell: { openPath: async () => '', openExternal: async () => {} } };
  return originalLoad.call(this, name, ...rest);
};
let plugin;
try { plugin = require('./main'); }
finally { Module._load = originalLoad; }

test('vault file routing stays inside the selected vault', () => {
  const root = path.join(process.cwd(), 'some-vault');
  const file = { extension: 'md' };
  const app = { vault: { adapter: { getBasePath: () => root }, getAbstractFileByPath: name => name === 'notes/work.md' ? file : null } };
  assert.equal(plugin.vaultFile(app, path.join(root, 'notes/work.md')), file);
  assert.equal(plugin.vaultFile(app, path.join(root, '../outside.md')), null);
  assert.equal(plugin.vaultFile(app, path.join(root, 'notes/missing.md')), null);
});

test('configured workspace roots expand home and deduplicate', () => {
  const roots = plugin.tidyRoots(['~/inbox', '~/inbox', '', '/tmp/example']);
  assert.equal(roots.length, 2);
  assert.equal(roots[0], path.join(require('node:os').homedir(), 'inbox'));
});

test('protocol links open within Inbox and wiki links stay with Obsidian', () => {
  const normal = {classList: {contains: () => false}};
  const wiki = {classList: {contains: name => name === 'internal-link'}};
  assert.equal(plugin.shouldHandleLink(normal, '#result'), false);
  assert.equal(plugin.shouldHandleLink(wiki, 'another-note'), false);
  assert.equal(plugin.shouldHandleLink(normal, 'file:///workspace/example/artifact.md#L10'), true);
  assert.equal(plugin.shouldHandleLink(normal, '../artifact.md'), true);
  assert.equal(plugin.shouldHandleLink(wiki, 'attachments/file.txt', '/inbox/tasks/task/receipt.md', {getTask: () => undefined}), true);
  assert.equal(plugin.shouldHandleLink(wiki, 'main.test.js', __filename, {getTask: () => undefined}), true);
});

test('task navigation remembers the previous task once and background refresh does not add history', async () => {
  const first = {key: 'first'}, second = {key: 'second'};
  const view = Object.create(plugin.ReceiptView.prototype);
  view.taskKey = ''; view.history = []; view.render = async () => {};
  view.plugin = {
    store: {getTask: key => key === 'first' ? first : key === 'second' ? second : undefined},
    openTask: async (task, options) => { await view.show(task, options.rememberHistory); return true; },
  };
  await view.show(first);
  await view.show(second);
  await view.show(second);
  await view.refreshContent();
  assert.deepEqual(view.history, ['first']);
  await view.goBack();
  assert.equal(view.taskKey, 'first');
  assert.deepEqual(view.history, []);
});

test('native tab change cancels a pending receipt open before it can steal focus', async () => {
  let finishOpen;
  const pending = new Promise(resolve => { finishOpen = resolve; });
  const task = {key: 'task-1', id: 'task-1', workspace: {kind: 'inbox'}};
  const target = {setViewState: () => pending};
  const unrelated = {};
  const focused = [];
  const instance = Object.create(plugin.InboxObsidianPlugin.prototype);
  instance.activeRequest = 0; instance.internalNavigationDepth = 0; instance.intentLeaf = null;
  instance.store = {getTask: () => task};
  instance.app = {workspace: {
    activeLeaf: unrelated,
    getLeavesOfType: () => [],
    getLeaf: () => target,
    setActiveLeaf: leaf => focused.push(leaf),
  }};
  const opening = instance.openTask(task);
  instance.cancelOnLeafChange(unrelated);
  finishOpen();
  await opening;
  assert.deepEqual(focused, []);
});

test('native tab change during artifact open leaves the new tab active', async () => {
  let finishOpen;
  const pending = new Promise(resolve => { finishOpen = resolve; });
  const source = {view: {taskKey: 'task-1'}};
  const other = {};
  let openOptions;
  const target = {parent: {}, openFile: (_file, options) => { openOptions = options; return pending; }};
  const focused = [];
  const instance = Object.create(plugin.InboxObsidianPlugin.prototype);
  instance.activeRequest = 0; instance.internalNavigationDepth = 0; instance.intentLeaf = null;
  instance.store = {getTask: () => undefined};
  instance.app = {
    vault: {adapter: {getBasePath: () => path.dirname(__filename)}, getAbstractFileByPath: () => ({extension: 'js', path: 'main.test.js'})},
    workspace: {activeLeaf: source, getLeavesOfType: () => [], getLeaf: () => target, setActiveLeaf: leaf => focused.push(leaf)},
  };
  const opening = instance.openFile(__filename, 3, source);
  instance.app.workspace.activeLeaf = other;
  instance.cancelOnLeafChange(other);
  finishOpen();
  await opening;
  assert.deepEqual(focused, []);
  assert.deepEqual(openOptions.eState, {line: 2});
});

test('unloading waits until the latest draft is persisted', async () => {
  let finishSave;
  const saved = new Promise(resolve => { finishSave = resolve; });
  const instance = Object.create(plugin.InboxObsidianPlugin.prototype);
  instance.saveQueue = Promise.resolve();
  instance.settings = {workspaceRoots: [], drafts: {'task-1': 'draft'}};
  instance.saveData = () => saved;
  let completed = false;
  const unloading = instance.onunload().then(() => { completed = true; });
  await Promise.resolve();
  assert.equal(completed, false);
  finishSave();
  await unloading;
  assert.equal(completed, true);
});

test('new task keeps long pasted text in memory and submits it with that request', () => {
  function element(tag = '') {
    return {
      tag, children: [], value: '', events: {}, isConnected: true,
      empty() { this.children = []; },
      createEl(name, props = {}) { const child = element(name); child.text = props.text; child.value = props.value || ''; this.children.push(child); return child; },
      createDiv() { return this.createEl('div'); },
      createSpan(props) { return this.createEl('span', props); },
      addEventListener(name, callback) { this.events[name] = callback; },
    };
  }
  const core = require('../sdk');
  const old = core.submitNew;
  const captured = [];
  core.submitNew = (...args) => { captured.push(args); return {state: 'written'}; };
  try {
    const workspace = {kind: 'inbox', root: '/inbox'};
    const modal = new plugin.NewTaskModal({}, {store: {workspaces: [workspace]}, refresh: async () => {}});
    modal.contentEl = element(); modal.close = () => {};
    modal.onOpen();
    const select = modal.contentEl.children.find(child => child.tag === 'select');
    select.value = workspace.root;
    const input = modal.contentEl.children.find(child => child.tag === 'textarea');
    const button = modal.contentEl.children.find(child => child.tag === 'button');
    const longText = 'a'.repeat(101);
    input.events.paste({clipboardData: {files: [], getData: () => longText}, preventDefault() {}});
    assert.equal(modal.attachments.length, 1);
    assert.equal(modal.attachments[0].bytes.toString('utf8'), longText);
    input.value = 'Please review this long text';
    button.onclick();
    assert.equal(captured.length, 1);
    assert.equal(captured[0][0], workspace);
    assert.equal(captured[0][2].attachments[0].bytes.toString('utf8'), longText);
  } finally { core.submitNew = old; }
});

test('localized view labels follow Obsidian language', () => {
  const view = Object.create(plugin.ReceiptView.prototype);
  view.taskKey = '';
  locale = 'en';
  assert.equal(view.getDisplayText(), 'Inbox receipt');
  locale = 'zh-cn';
  assert.equal(view.getDisplayText(), 'Inbox 回执');
  locale = 'en';
});

test('workspace discovery includes a Vault-local path and an external configured path', () => {
  const instance = Object.create(plugin.InboxObsidianPlugin.prototype);
  instance.settings = {workspaceRoots: ['/external/inbox']};
  instance.app = {vault: {adapter: {getBasePath: () => '/vault'}}};
  assert.deepEqual(instance.workspaceRoots(), ['/external/inbox', '/vault', path.join(require('node:os').homedir(), 'inbox')]);
});
