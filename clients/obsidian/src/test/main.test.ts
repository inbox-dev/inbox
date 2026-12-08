import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, expect, test, vi } from 'vitest';

const state = vi.hoisted(() => ({
  notices: [] as string[],
  externalUrls: [] as string[],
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
  class Notice {
    constructor(message: string) {
      state.notices.push(message);
    }
  }
  return {
    Plugin,
    ItemView,
    Notice,
    MarkdownRenderer: {
      renderMarkdown: vi.fn(async () => {}),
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
      activeLeaf: leftLeaf,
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
