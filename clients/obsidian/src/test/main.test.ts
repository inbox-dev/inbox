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
    },
  };
  const plugin = new InboxObsidianPlugin(app);
  return { app, plugin, leftLeaf, rightLeaf, openedFiles };
}

test('split layout keeps hard-linked receipts on the left and routes secondary files to the right split', async () => {
  const fx = makeFixture();
  const { plugin, openedFiles } = makeApp(fx.root);
  await plugin.onload();

  await plugin.handleFileOpen({ path: 'action/alpha.md' });
  expect(openedFiles).toEqual([]);

  await plugin.handleFileOpen({ path: 'projects/inbox/artifacts/report.md' });
  expect(openedFiles).toHaveLength(1);
  expect(openedFiles[0]?.leaf).toBe('right');
  expect(openedFiles[0]?.file.path).toBe('projects/inbox/artifacts/report.md');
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

test('handleEditorPaste converts pasted images and long text into Inbox attachments', async () => {
  const fx = makeFixture();
  const { plugin } = makeApp(fx.root);
  await plugin.onload();

  const inserted: string[] = [];
  const editor = { replaceSelection: (s: string) => inserted.push(s) };
  const longText = Array.from({ length: 105 }, (_, i) => `line ${i + 1}`).join('\n');
  let prevented = false;
  const handled = await plugin.handleEditorPaste(
    {
      preventDefault: () => {
        prevented = true;
      },
      clipboardData: {
        files: [],
        getData: () => longText,
      },
    } as any,
    editor,
    { path: 'action/alpha.md' },
  );
  expect(handled).toBe(true);
  expect(prevented).toBe(true);
  expect(inserted[0]).toMatch(
    /\[pasted-text\.txt\]\(\.\.\/\.inbox\/tasks\/alpha\/attachments\/.*-pasted-text\.txt\)/,
  );
});

test('handleVaultModify auto-queues saved receipt replies once', async () => {
  const fx = makeFixture();
  const { plugin } = makeApp(fx.root);
  await plugin.onload();

  fs.writeFileSync(
    fx.hardlinkView,
    '---\nstatus: needs-you\n---\n\n## Conclusion\nReady\n\n## Your reply\nShip it\n',
  );
  await plugin.handleVaultModify({ path: 'action/alpha.md' });
  const replyDir = path.join(fx.taskDir, '.run', 'reply-inbox');
  expect(fs.readdirSync(replyDir)).toHaveLength(1);

  await plugin.handleVaultModify({ path: 'action/alpha.md' });
  expect(fs.readdirSync(replyDir)).toHaveLength(1);
});
