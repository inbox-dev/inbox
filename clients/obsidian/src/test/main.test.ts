import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, expect, test, vi } from 'vitest';

const state = vi.hoisted(() => ({
  notices: [] as string[],
  externalUrls: [] as string[],
  lastModal: null as any,
}));

vi.mock('electron', () => ({
  shell: {
    openExternal: vi.fn(async (url: string) => {
      state.externalUrls.push(url);
    }),
    openPath: vi.fn(async () => ''),
  },
}));

vi.mock('obsidian', () => {
  class Plugin {
    app: any;
    constructor(app: any) {
      this.app = app;
    }
    registerView() {}
    registerExtensions() {}
    registerEvent() {}
    registerInterval() {}
  }
  class ItemView {
    leaf: any;
    contentEl: any;
    constructor(leaf: any) {
      this.leaf = leaf;
      this.contentEl = {
        children: [] as any[],
        empty() {
          this.children = [];
        },
        addClass() {},
        createEl(tag: string, opts?: any) {
          const el = { tag, ...opts };
          this.children.push(el);
          return el;
        },
        createDiv(opts?: any) {
          const el = { tag: 'div', ...opts };
          this.children.push(el);
          return el;
        },
      };
    }
  }
  class FileView extends ItemView {
    file: any = null;
    async onLoadFile(file: any) {
      this.file = file;
    }
    async onUnloadFile() {
      this.file = null;
    }
  }
  class Notice {
    constructor(message: string) {
      state.notices.push(message);
    }
  }
  class FuzzySuggestModal {
    app: any;
    placeholder = '';
    handlers: Array<{ modifiers: string[]; key: string; cb: (evt: any) => any }> = [];
    scope = {
      register: (modifiers: string[], key: string, cb: (evt: any) => any) => {
        this.handlers.push({ modifiers, key, cb });
      },
    };
    chooser = {
      selectedItem: 0,
      values: [] as unknown[],
      setSelectedItem: (idx: number) => {
        this.chooser.selectedItem = idx;
      },
    };
    constructor(app: any) {
      this.app = app;
    }
    setPlaceholder(p: string) {
      this.placeholder = p;
    }
    open() {
      state.lastModal = this;
    }
    close() {}
  }
  return {
    Plugin,
    ItemView,
    FileView,
    Notice,
    FuzzySuggestModal,
    MarkdownRenderer: {
      render: vi.fn(async () => {}),
    },
  };
});

import { InboxObsidianPlugin, InboxPreviewView, PREVIEW_VIEW } from '../main.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  state.notices.length = 0;
  state.externalUrls.length = 0;
  while (cleanups.length) cleanups.pop()?.();
});

function makeFixture() {
  const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-obsidian-thin-')));
  cleanups.push(() => fs.rmSync(root, { recursive: true, force: true }));
  const taskDir = path.join(root, '.inbox', 'tasks', 'alpha');
  fs.mkdirSync(path.join(taskDir, '.run'), { recursive: true });
  fs.mkdirSync(path.join(root, 'action'), { recursive: true });
  fs.mkdirSync(path.join(root, 'projects', 'inbox', 'artifacts'), { recursive: true });

  const receipt = path.join(taskDir, 'receipt.md');
  fs.writeFileSync(receipt, '---\nstatus: needs-you\n---\n\n## Conclusion\nReady\n\n## Your reply\n');
  fs.writeFileSync(path.join(taskDir, '.run', 'progress.log'), 'step 1\nstep 2\n');
  fs.writeFileSync(path.join(taskDir, '.run', 'chat.md'), '# Chat\nHello\n');
  const hardlinkView = path.join(root, 'action', 'alpha.md');
  fs.linkSync(receipt, hardlinkView);

  const artifact = path.join(root, 'projects', 'inbox', 'artifacts', 'report.md');
  fs.writeFileSync(artifact, '# Report\n');
  fs.writeFileSync(path.join(root, 'new.md'), '---\nproject: auto\n---\n');
  return { root, taskDir, receipt, hardlinkView, artifact };
}

function makeApp(root: string) {
  const openedFiles: Array<{ leaf: string; file: any }> = [];
  const fallbackOpenLinks: Array<{ linktext: string; sourcePath: string }> = [];
  const rightLeaf: any = {
    parent: {},
    view: null,
    async openFile(file: any) {
      openedFiles.push({ leaf: 'right', file });
    },
    async setViewState(s: { type: string }) {
      if (s.type === PREVIEW_VIEW) {
        rightLeaf.view = new InboxPreviewView(rightLeaf, plugin);
      }
    },
  };
  const leftLeaf: any = {
    parent: {},
    view: { file: { path: 'action/alpha.md' } },
    async openFile(file: any) {
      openedFiles.push({ leaf: 'left', file });
    },
  };
  const openLinkText = vi.fn(async (linktext: string, sourcePath: string) => {
    fallbackOpenLinks.push({ linktext, sourcePath });
  });
  const app: any = {
    vault: {
      adapter: { getBasePath: () => root },
      getAbstractFileByPath: (rel: string) => (fs.existsSync(path.join(root, rel)) ? { path: rel } : null),
      cachedRead: async (file: { path: string }) => fs.readFileSync(path.join(root, file.path), 'utf8'),
      on: () => ({}),
    },
    workspace: {
      getMostRecentLeaf: () => leftLeaf,
      getLeavesOfType: () => [],
      getLeaf: () => rightLeaf,
      revealLeaf: () => {},
      on: () => ({}),
      openLinkText,
    },
  };
  const plugin = new InboxObsidianPlugin(app);
  return {
    app,
    plugin,
    leftLeaf,
    rightLeaf,
    openedFiles,
    fallbackOpenLinks,
    originalOpenLinkText: openLinkText,
  };
}

test('split layout keeps hard-linked receipts on the left and routes secondary files to the right split', async () => {
  const fx = makeFixture();
  const { plugin, openedFiles } = makeApp(fx.root);
  await plugin.onload();

  await plugin.handleFileOpen({ path: 'action/alpha.md' });
  expect(openedFiles).toEqual([]);

  await plugin.handleFileOpen({ path: 'projects/inbox/artifacts/report.md' });
  expect(openedFiles).toEqual([
    { leaf: 'right', file: { path: 'projects/inbox/artifacts/report.md' } },
    { leaf: 'left', file: { path: 'action/alpha.md' } },
  ]);
});

test('rightLeaf ignores an existing preview tab in the same split group as the receipt', async () => {
  const fx = makeFixture();
  const { app, plugin, leftLeaf, rightLeaf } = makeApp(fx.root);
  const sameGroupPreview = { parent: leftLeaf.parent, view: null };
  app.workspace.getLeavesOfType = () => [sameGroupPreview];
  await plugin.onload();

  expect(plugin.rightLeaf()).toBe(rightLeaf);
});

test('openLinkBeside opens vault artifacts on the right and .inbox logs in read-only preview', async () => {
  const fx = makeFixture();
  const { plugin, rightLeaf, openedFiles } = makeApp(fx.root);
  await plugin.onload();

  await plugin.openLinkBeside('/projects/inbox/artifacts/report.md', fx.hardlinkView);
  expect(openedFiles.at(-1)?.file.path).toBe('projects/inbox/artifacts/report.md');

  await plugin.openLinkBeside('/.inbox/tasks/alpha/.run/progress.log', fx.hardlinkView);
  expect(rightLeaf.view).toBeInstanceOf(InboxPreviewView);
  expect(rightLeaf.view.contentEl.children[0]?.text).toBe('step 1\nstep 2\n');
});

test('workspace.openLinkText intercepts Live Preview .inbox chat links (with or without leading slash) and restores on unload', async () => {
  const fx = makeFixture();
  const { app, plugin, rightLeaf, fallbackOpenLinks, originalOpenLinkText } = makeApp(fx.root);
  await plugin.onload();

  await app.workspace.openLinkText('/.inbox/tasks/alpha/.run/chat.md', 'action/alpha.md');
  expect(rightLeaf.view).toBeInstanceOf(InboxPreviewView);
  expect(rightLeaf.view.file).toBe(path.join(fx.taskDir, '.run', 'chat.md'));
  expect(fallbackOpenLinks).toEqual([]);

  await app.workspace.openLinkText('.inbox/tasks/alpha/.run/chat.md', 'action/alpha.md');
  expect(rightLeaf.view.file).toBe(path.join(fx.taskDir, '.run', 'chat.md'));
  expect(fallbackOpenLinks).toEqual([]);

  // Uncreated notes still fall through to Obsidian default openLinkText.
  await app.workspace.openLinkText('NonExistentNote', 'action/alpha.md');
  expect(fallbackOpenLinks).toEqual([{ linktext: 'NonExistentNote', sourcePath: 'action/alpha.md' }]);

  plugin.onunload();
  expect(app.workspace.openLinkText).toBe(originalOpenLinkText);
});

test('handleEditorPaste converts long single-line text (> 100 chars) into Inbox attachments and falls back to activeLeaf file', async () => {
  const fx = makeFixture();
  const { plugin } = makeApp(fx.root);
  await plugin.onload();

  const inserted: string[] = [];
  const editor = { replaceSelection: (s: string) => inserted.push(s) };
  const longText = '这是一段超过一百个字符的单行长文本粘贴测试。'.repeat(6);
  let prevented = false;
  const handled = await plugin.handleEditorPaste(
    {
      defaultPrevented: false,
      preventDefault: () => {
        prevented = true;
      },
      clipboardData: {
        files: [],
        getData: () => longText,
      },
    } as any,
    editor,
    null,
  );
  expect(handled).toBe(true);
  expect(prevented).toBe(true);
  expect(inserted[0]).toMatch(
    /\[pasted-text\.txt\]\(\.\.\/\.inbox\/tasks\/alpha\/attachments\/.*-pasted-text\.txt\)/,
  );
});

test('onload syncs workspace visibility to Obsidian app.json and generates matching File Explorer CSS', async () => {
  const fx = makeFixture();
  fs.mkdirSync(path.join(fx.root, '.obsidian'), { recursive: true });
  fs.writeFileSync(path.join(fx.root, '.obsidian', 'app.json'), JSON.stringify({ promptDelete: false }));
  fs.mkdirSync(path.join(fx.root, '.vscode'), { recursive: true });
  fs.mkdirSync(path.join(fx.root, 'extra-hidden'), { recursive: true });
  fs.writeFileSync(
    path.join(fx.root, '.vscode', 'settings.json'),
    JSON.stringify({ 'files.exclude': { 'extra-hidden': true } }),
  );

  const { plugin } = makeApp(fx.root);
  await plugin.onload();

  const css = plugin.syncVisibility();
  expect(css).toContain('.nav-file:has(> .nav-file-title[data-path="AGENTS.md"])');
  expect(css).toContain('.nav-folder:has(> .nav-folder-title[data-path="attach"])');
  expect(css).toContain('.nav-folder:has(> .nav-folder-title[data-path="extra-hidden"])');
  expect(css).toContain('order: -1;');

  const appJson = JSON.parse(fs.readFileSync(path.join(fx.root, '.obsidian', 'app.json'), 'utf8'));
  expect(appJson.promptDelete).toBe(false);
  expect(appJson.userIgnoreFilters).toEqual(['AGENTS.md', 'attach/', 'extra-hidden/']);
});

test('Cmd+S on receipt queues reply, clears editor answer, and skips empty replies', async () => {
  const fx = makeFixture();
  const { plugin, leftLeaf } = makeApp(fx.root);
  await plugin.onload();

  let editorContent = '---\nstatus: needs-you\n---\n\n## Conclusion\nReady\n\n## Your reply\n';
  leftLeaf.view.editor = {
    getValue: () => editorContent,
    setValue: (v: string) => {
      editorContent = v;
    },
    replaceSelection: () => {},
  };

  // Empty reply: Cmd+S should NOT be intercepted so frontmatter saves work normally.
  let prevented = false;
  const ignoredEmpty = plugin.handleKeydown({
    metaKey: true,
    ctrlKey: false,
    altKey: false,
    shiftKey: false,
    isComposing: false,
    defaultPrevented: false,
    key: 's',
    preventDefault: () => {
      prevented = true;
    },
    stopPropagation: () => {},
  } as any);
  expect(ignoredEmpty).toBe(false);
  expect(prevented).toBe(false);

  // Non-empty reply: Cmd+S intercepts, queues reply-inbox, and clears reply area.
  editorContent += 'Looks great, ship it!\n';
  const handled = plugin.handleKeydown({
    metaKey: true,
    ctrlKey: false,
    altKey: false,
    shiftKey: false,
    isComposing: false,
    defaultPrevented: false,
    key: 's',
    preventDefault: () => {
      prevented = true;
    },
    stopPropagation: () => {},
  } as any);
  expect(handled).toBe(true);
  expect(prevented).toBe(true);
  await new Promise((r) => setTimeout(r, 10));

  const replyInbox = path.join(fx.taskDir, '.run', 'reply-inbox');
  const queuedFiles = fs.readdirSync(replyInbox).filter((f) => f.endsWith('.md'));
  expect(queuedFiles.length).toBe(1);
  expect(fs.readFileSync(path.join(replyInbox, queuedFiles[0] || ''), 'utf8')).toBe('Looks great, ship it!');
  expect(editorContent).toBe('---\nstatus: needs-you\n---\n\n## Conclusion\nReady\n\n## Your reply\n\n');
  expect(state.notices).toContain('Inbox: reply sent');
});

test('Cmd+Enter on new.md submits to .inbox/queue and resets editor to frontmatter', async () => {
  const fx = makeFixture();
  const { plugin, leftLeaf } = makeApp(fx.root);
  await plugin.onload();

  let editorContent = '---\nproject: inbox\n---\n\nFix doing to done jump\n';
  leftLeaf.view = {
    file: { path: 'new.md' },
    editor: {
      getValue: () => editorContent,
      setValue: (v: string) => {
        editorContent = v;
      },
      replaceSelection: () => {},
    },
  };

  let prevented = false;
  const handled = plugin.handleKeydown({
    metaKey: true,
    ctrlKey: false,
    altKey: false,
    shiftKey: false,
    isComposing: false,
    defaultPrevented: false,
    key: 'Enter',
    preventDefault: () => {
      prevented = true;
    },
    stopPropagation: () => {},
  } as any);
  expect(handled).toBe(true);
  expect(prevented).toBe(true);
  await new Promise((r) => setTimeout(r, 10));

  const queueDir = path.join(fx.root, '.inbox', 'queue');
  const queued = fs.readdirSync(queueDir).filter((f) => f.endsWith('.md'));
  expect(queued.length).toBe(1);
  const queuedText = fs.readFileSync(path.join(queueDir, queued[0] || ''), 'utf8');
  expect(queuedText).toContain('project: inbox');
  expect(queuedText).toContain('Fix doing to done jump');
  expect(editorContent).toBe('---\nproject: inbox\n---\n\n');
  expect(state.notices).toContain('Inbox: task submitted');
});

test('handleFileOpen does not reopen a vanished primaryFile', async () => {
  const fx = makeFixture();
  const { plugin, openedFiles } = makeApp(fx.root);
  await plugin.onload();

  // Remove the original primaryFile from disk so vault lookup returns null.
  fs.unlinkSync(fx.hardlinkView);
  await plugin.handleFileOpen({ path: 'projects/inbox/artifacts/report.md' });

  expect(openedFiles.map((e) => e.leaf)).toEqual(['right']);
  expect(plugin.primaryFile).toBeUndefined();
});

test('openReceiptLinkPicker lists artifacts first and opens selection in right split', async () => {
  const fx = makeFixture();
  fs.writeFileSync(
    fx.receipt,
    [
      '---',
      'status: needs-you',
      '---',
      '## 摘要',
      '',
      '见 [子任务](/.inbox/tasks/child-1/receipt.md) 和 [说明](/.inbox/tasks/demo/scratch/note.md)。',
      '',
      '## 产物',
      '',
      '- [完整报告](/projects/inbox/artifacts/report.md)',
      '',
      '## 会话',
      '',
      '- [progress.log](/.inbox/tasks/demo/.run/progress.log) · [chat.md](/.inbox/tasks/demo/.run/chat.md)',
      '',
      '## 回复',
      '',
      '- [draft-ignored](/projects/inbox/artifacts/ignored.md)',
    ].join('\n'),
  );
  const { plugin, openedFiles } = makeApp(fx.root);
  await plugin.onload();

  state.lastModal = null;
  expect(plugin.openReceiptLinkPicker()).toBe(true);
  expect(state.lastModal).toBeTruthy();
  const items = state.lastModal.getItems();
  expect(items.map((i: any) => i.group)).toEqual(['artifact', 'task', 'other', 'log', 'log']);
  expect(state.lastModal.getItemText(items[0])).toBe('1. [artifact] 完整报告');

  state.lastModal.onChooseItem(items[0]);
  await new Promise((r) => setTimeout(r, 10));
  expect(openedFiles).toContainEqual({
    leaf: 'right',
    file: { path: 'projects/inbox/artifacts/report.md' },
  });
});

test('openNextPendingTask cycles needs-you -> your-todo -> review and opens visible hardlink', async () => {
  const fx = makeFixture();
  const task2Dir = path.join(fx.root, '.inbox', 'tasks', 'task-review');
  fs.mkdirSync(path.join(task2Dir, '.run'), { recursive: true });
  const task2Receipt = path.join(task2Dir, 'receipt.md');
  fs.writeFileSync(task2Receipt, '---\nstatus: review\n---\n## 摘要\n\n完成\n\n## 回复\n');
  fs.mkdirSync(path.join(fx.root, 'done'), { recursive: true });
  fs.linkSync(task2Receipt, path.join(fx.root, 'done', 'task-review.md'));

  const { plugin, openedFiles } = makeApp(fx.root);
  await plugin.onload();

  // Current active task is `demo` (needs-you), so next pending should jump to `task-review` (done/task-review.md).
  const next = await plugin.openNextPendingTask();
  expect(next?.id).toBe('task-review');
  expect(openedFiles).toContainEqual({
    leaf: 'left',
    file: { path: 'done/task-review.md' },
  });

  // Detached primaryLeaf (parent=undefined) falls back cleanly instead of silently failing.
  plugin.primaryLeaf = {
    parent: undefined,
    view: {},
    openFile: vi.fn(async () => {
      throw new Error('should not open on detached leaf');
    }),
    setViewState: vi.fn(async () => {}),
  } as any;
  const wrapped = await plugin.openNextPendingTask();
  expect(wrapped?.id).toBe('task-review');
});

test('openTaskSwitcher lists all non-closed statuses across action/done/doing/later and opens selection', async () => {
  const fx = makeFixture();
  const makeTask = (id: string, status: string, folder: string) => {
    const dir = path.join(fx.root, '.inbox', 'tasks', id);
    fs.mkdirSync(path.join(dir, '.run'), { recursive: true });
    const rcpt = path.join(dir, 'receipt.md');
    fs.writeFileSync(rcpt, `---\nstatus: ${status}\n---\n## 摘要\n\n${id}\n\n## 回复\n`);
    fs.mkdirSync(path.join(fx.root, folder), { recursive: true });
    fs.linkSync(rcpt, path.join(fx.root, folder, `${id}.md`));
  };
  makeTask('t-done', 'review', 'done');
  makeTask('t-doing', 'running', 'doing');
  makeTask('t-later', 'later', 'later');
  makeTask('t-closed', 'closed', 'archive');

  const { plugin, openedFiles } = makeApp(fx.root);
  await plugin.onload();

  state.lastModal = null;
  expect(plugin.openTaskSwitcher()).toBe(true);
  const items = state.lastModal.getItems();
  // Active task `alpha` (needs-you) is placed after other active statuses, `closed` is excluded, `new` at end.
  expect(items.map((i: any) => i.task?.id ?? i.kind)).toEqual([
    't-done',
    't-doing',
    't-later',
    'alpha',
    'new',
  ]);
  expect(items.map((i: any) => i.bucket)).toEqual(['done', 'doing', 'later', 'action', 'new']);

  state.lastModal.onChooseItem(items[2]); // pick `t-later` across status
  await new Promise((r) => setTimeout(r, 10));
  expect(openedFiles).toContainEqual({
    leaf: 'left',
    file: { path: 'later/t-later.md' },
  });

  // Home-row Ctrl+J / Ctrl+K navigation moves selection without arrow keys.
  state.lastModal.chooser.values = items;
  state.lastModal.chooser.selectedItem = 0;
  const ctrlJ = state.lastModal.handlers.find((h: any) => h.key === 'j');
  const ctrlK = state.lastModal.handlers.find((h: any) => h.key === 'k');
  expect(ctrlJ).toBeTruthy();
  expect(ctrlK).toBeTruthy();
  ctrlJ.cb({ preventDefault: () => {} });
  expect(state.lastModal.chooser.selectedItem).toBe(1);
  ctrlK.cb({ preventDefault: () => {} });
  expect(state.lastModal.chooser.selectedItem).toBe(0);
});
