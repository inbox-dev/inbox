import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { beforeEach, expect, test, vi } from 'vitest';

const state = vi.hoisted(() => ({
  notices: [] as string[],
}));

vi.mock('obsidian', () => {
  class Plugin {
    app: any;
    views = new Map<string, (leaf: any) => any>();
    extensions: Array<{ exts: string[]; viewType: string }> = [];
    constructor(app: any) {
      this.app = app;
    }
    registerView(type: string, creator: (leaf: any) => any) {
      this.views.set(type, creator);
    }
    registerExtensions(exts: string[], viewType: string) {
      this.extensions.push({ exts, viewType });
    }
    registerEvent() {}
    addCommand() {}
  }
  class ItemView {
    app: any;
    leaf: any;
    contentEl: any;
    constructor(leaf: any) {
      this.leaf = leaf;
      this.app = leaf?.app;
      this.contentEl = {
        classes: [] as string[],
        children: [] as any[],
        empty() {
          this.children = [];
        },
        addClass(cls: string) {
          this.classes.push(cls);
        },
        createEl(tag: string, opts?: any) {
          const el: any = { tag, ...opts };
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
  return {
    Plugin,
    ItemView,
    FileView,
    Notice,
    Platform: { isMobile: true, isDesktop: false },
  };
});

import { HTML_PREVIEW_VIEW, type HtmlPreviewView } from '../html-view.ts';
import { applyMobileAction, classifyRemotePath, clearNewDraft, InboxMobilePlugin } from '../mobile.ts';

beforeEach(() => {
  state.notices = [];
});

test('classifyRemotePath matches new.md and active work buckets only', () => {
  expect(classifyRemotePath('new.md')).toBe('new');
  expect(classifyRemotePath('action/foo.md')).toBe('action');
  expect(classifyRemotePath('0-action/foo.md')).toBe('action');
  expect(classifyRemotePath('doing/foo.md')).toBe('doing');
  expect(classifyRemotePath('done/foo.md')).toBe('done');
  expect(classifyRemotePath('later/foo.md')).toBe('later');
  expect(classifyRemotePath('projects/inbox/artifacts/doc.md')).toBe('none');
  expect(classifyRemotePath('pull.md')).toBe('none');
});

test('applyMobileAction handles new.md, reply send, close, later, and empty guards', () => {
  const emptyNew = '---\nproject: auto\n---\n\n> ✓ 已收到（15:35:00）：「old」已入队处理\n\n- [ ] send\n';
  expect(applyMobileAction(emptyNew, 'new', 'send')).toEqual({ ok: false, emptyReason: true });

  const filledNew = `${emptyNew}\nCheck daily report\n`;
  const sentNew = applyMobileAction(filledNew, 'new', 'send');
  expect(sentNew.ok).toBe(true);
  expect(sentNew.nextContent).toContain('- [x] send');
  expect(sentNew.nextContent).toContain('Check daily report');
  expect(sentNew.nextContent).not.toContain('已收到');

  const receipt =
    '---\nstatus: needs-you\n---\n## 摘要\n\nDone.\n\n## 回复\n\n- [ ] send\n- [ ] close\n- [ ] later\n';
  expect(applyMobileAction(receipt, 'action', 'send')).toEqual({ ok: false, emptyReason: true });

  const closed = applyMobileAction(receipt, 'action', 'close');
  expect(closed.ok).toBe(true);
  expect(closed.nextContent).toContain('- [x] close');

  const replied = applyMobileAction(`${receipt}\nLooks good, ship it\n`, 'action', 'send');
  expect(replied.ok).toBe(true);
  expect(replied.nextContent).toContain('- [x] send');
  expect(replied.nextContent).toContain('Looks good, ship it');

  expect(clearNewDraft(filledNew)).toBe('---\nproject: auto\n---\n\n- [ ] send\n');
});

test('InboxMobilePlugin triggers instant toast and writes checkbox directly to vault', async () => {
  let content = '---\nproject: auto\n---\n\n- [ ] send\n\nHello from iPhone\n';
  const file = { path: 'new.md' };
  const leaf = {
    view: {
      file,
      editor: { getValue: () => content, setValue: (v: string) => (content = v) },
    },
  };
  const app: any = {
    vault: {
      adapter: {},
      getAbstractFileByPath: () => file,
      read: async () => content,
      modify: async (_f: any, next: string) => {
        content = next;
      },
    },
    workspace: {
      getMostRecentLeaf: () => leaf,
      getLeavesOfType: () => [leaf],
      on: () => ({}),
    },
  };

  const plugin = new InboxMobilePlugin(app);
  plugin.onload();
  const ok = await plugin.triggerActiveAction('send');
  expect(ok).toBe(true);
  expect(content).toContain('- [x] send');
  expect(state.notices.length).toBe(1);
  expect(state.notices[0]).toContain('✓');
  plugin.onunload();
});

test('HtmlPreviewView registers html/htm extensions and renders sandboxed iframe srcdoc', async () => {
  const html = '<!doctype html><html><body><h1>Mobile Report</h1></body></html>';
  const file = { path: 'projects/demo/artifacts/report.html', basename: 'report', name: 'report.html' };
  const app: any = {
    vault: {
      adapter: {},
      getAbstractFileByPath: () => file,
      read: async () => html,
    },
    workspace: {
      getMostRecentLeaf: () => null,
      getLeavesOfType: () => [],
      on: () => ({}),
    },
  };
  const plugin: any = new InboxMobilePlugin(app);
  plugin.onload();
  expect(plugin.views.has(HTML_PREVIEW_VIEW)).toBe(true);
  expect(plugin.extensions).toContainEqual({ exts: ['html'], viewType: HTML_PREVIEW_VIEW });
  expect(plugin.extensions).toContainEqual({ exts: ['htm'], viewType: HTML_PREVIEW_VIEW });

  const view: HtmlPreviewView = plugin.views.get(HTML_PREVIEW_VIEW)({ app });
  expect(view.canAcceptExtension('HTML')).toBe(true);
  expect(view.canAcceptExtension('md')).toBe(false);
  await view.onLoadFile(null as any);
  await view.onLoadFile(file);
  expect(view.getDisplayText()).toBe('report');
  const frame: any = view.getIframe();
  expect(frame?.tag).toBe('iframe');
  expect(frame?.attr?.sandbox).toBe('allow-scripts allow-forms allow-popups');
  expect(frame?.srcdoc).toBe(html);
  await view.onUnloadFile(file);
  expect(view.getIframe()).toBeUndefined();
});

test('built dist/obsidian/main.js loads on Obsidian Mobile with zero Node/Electron requires', () => {
  const bundlePath = path.resolve(import.meta.dirname, '../../../dist/obsidian/main.js');
  if (!fs.existsSync(bundlePath)) return;
  const code = fs.readFileSync(bundlePath, 'utf8');

  class FakePlugin {
    app: any;
    constructor(app: any) {
      this.app = app;
    }
    registerView() {}
    registerExtensions() {}
    registerEvent() {}
    addCommand() {}
  }
  class FakeItemView {
    leaf: any;
    constructor(leaf: any) {
      this.leaf = leaf;
    }
  }
  class FakeFileView extends FakeItemView {}
  const fakeObsidian = {
    Plugin: FakePlugin,
    ItemView: FakeItemView,
    FileView: FakeFileView,
    Notice: class {},
    Platform: { isMobile: true, isDesktop: false },
  };
  const mobileRequire = (id: string) => {
    if (id === 'obsidian') return fakeObsidian;
    throw new Error(`FORBIDDEN_ON_MOBILE: ${id}`);
  };
  const mod = { exports: {} as any };
  const fn = vm.runInNewContext(`(function(require, module, exports) {\n${code}\n})`, {
    console,
    setTimeout,
    clearTimeout,
  });
  fn(mobileRequire, mod, mod.exports);
  const AdaptivePlugin = mod.exports;
  const app = {
    vault: { adapter: {}, getAbstractFileByPath: () => null },
    workspace: { getMostRecentLeaf: () => null, getLeavesOfType: () => [], on: () => ({}) },
  };
  const instance = new AdaptivePlugin(app, {});
  expect(() => instance.onload()).not.toThrow();
  expect(() => instance.onunload?.()).not.toThrow();
});
