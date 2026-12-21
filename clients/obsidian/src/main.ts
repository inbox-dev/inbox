import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { shell } from 'electron';
import {
  type App,
  FuzzySuggestModal,
  ItemView,
  MarkdownRenderer,
  Notice,
  type ObsidianEditor,
  Plugin,
  type VaultFile,
  type WorkspaceLeaf,
} from 'obsidian';
import {
  buildObsidianExplorerCss,
  createAttachment,
  DEFAULT_LONG_TEXT_THRESHOLD,
  discoverWorkspaces,
  inside,
  isLongPasteText,
  localizeError,
  parseLink,
  queueSavedReply,
  readProgressTail,
  real,
  resolveWorkspaceHiddenEntries,
  resolveWorkspaceSortOrder,
  splitAnswer,
  submitNew,
  syncObsidianIgnoreFilters,
  type TaskRecord,
  TaskStore,
  type WorkspaceRef,
} from '../../sdk/src/index.ts';
import { registerHtmlPreview } from './html-view.ts';
import {
  extractReceiptLinks,
  findVisibleTaskRelPath,
  listSwitchableTasks,
  pickNextPendingTask,
  type ReceiptLinkItem,
  type TaskSwitchItem,
} from './keyboard.ts';

export const PREVIEW_VIEW = 'inbox-preview';
export const VISIBILITY_STYLE_ID = 'inbox-workspace-visibility';
const MAX_PREVIEW_BYTES = 4 * 1024 * 1024;
const IMAGE_MIME_EXT: Record<string, string> = {
  'image/png': 'png',
  'image/jpeg': 'jpg',
  'image/gif': 'gif',
  'image/webp': 'webp',
};

function normalizeHref(href: string): string {
  if (/^vscode:\/\/file\//i.test(href)) return `file:///${href.slice('vscode://file/'.length)}`;
  return href;
}

function vaultAbsPath(app: { vault: { adapter: { getBasePath?: () => string } } }, rel?: string): string {
  const base = app.vault.adapter.getBasePath?.();
  if (!base || !rel) return '';
  return path.join(base, rel);
}

function vaultFileForAbs(
  app: {
    vault: {
      adapter: { getBasePath?: () => string };
      getAbstractFileByPath(p: string): VaultFile | null;
    };
  },
  absFile: string,
): VaultFile | null {
  const base = app.vault.adapter.getBasePath?.();
  if (!base) return null;
  const root = real(base) || path.resolve(base);
  const target = real(absFile) || path.resolve(absFile);
  if (!inside(target, root)) return null;
  const rel = path.relative(root, target).split(path.sep).join('/');
  return rel && !rel.startsWith('..') && !rel.split('/').some((part) => part.startsWith('.'))
    ? app.vault.getAbstractFileByPath(rel)
    : null;
}

function isRuntimeLog(file: string): boolean {
  const normalized = file.split(path.sep).join('/');
  return /\/\.inbox\/tasks\/[^/]+\/\.run\/(?:progress\.log|chat\.md)$/i.test(normalized);
}

function extractComposeSubmission(raw: string): { frontmatter: string; submission: string } | null {
  const normalized = raw.replace(/\r\n/g, '\n');
  let frontmatter = '';
  let body = normalized;
  if (normalized.startsWith('---\n')) {
    const end = normalized.indexOf('\n---\n', 4);
    if (end >= 0) {
      frontmatter = normalized.slice(0, end + 5);
      body = normalized.slice(end + 5);
    }
  }
  const cleaned = body
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/^> *(?:已收下|Accepted)[^\n]*\n?/gm, '')
    .trim();
  if (!cleaned) return null;
  return {
    frontmatter,
    submission: frontmatter ? `${frontmatter}${cleaned}\n` : `${cleaned}\n`,
  };
}

function formatAttachmentForFile(docFile: string, storedPath: string, markdown: string): string {
  const docDir = path.dirname(path.resolve(docFile));
  const rel = encodeURI(path.relative(docDir, storedPath).split(path.sep).join('/'));
  const open = markdown.lastIndexOf('](');
  if (open < 0) return markdown;
  return `${markdown.slice(0, open + 2)}${rel})`;
}

export class InboxPreviewView extends ItemView {
  plugin: InboxObsidianPlugin;
  file = '';
  title = 'Preview';

  constructor(leaf: WorkspaceLeaf, plugin: InboxObsidianPlugin) {
    super(leaf);
    this.plugin = plugin;
  }

  override getViewType(): string {
    return PREVIEW_VIEW;
  }

  override getDisplayText(): string {
    return this.title;
  }

  override getIcon(): string {
    return 'file-text';
  }

  async showFile(file: string): Promise<void> {
    this.file = file;
    this.title = path.basename(file) || 'Preview';
    this.contentEl.empty();
    this.contentEl.addClass('inbox-preview-view');
    const normalized = file.split(path.sep).join('/');
    if (/\/\.inbox\/tasks\/[^/]+\/\.run\/progress\.log$/i.test(normalized)) {
      const task = this.plugin.store.tasks.find((t) => t.progress === file);
      const text = task ? readProgressTail(task, 500) : '';
      this.contentEl.createEl('pre', { text: text || '(empty)', cls: 'inbox-log-body' });
      return;
    }
    try {
      const stat = fs.statSync(file);
      if (!stat.isFile() || stat.size > MAX_PREVIEW_BYTES) {
        this.contentEl.createEl('p', { text: 'File is too large to preview inline.' });
        return;
      }
      const text = fs.readFileSync(file, 'utf8');
      if (/\.(md|markdown)$/i.test(file)) {
        const box = this.contentEl.createDiv({ cls: 'inbox-markdown' });
        await MarkdownRenderer.render(this.plugin.app, text, box, file, this.plugin);
      } else {
        this.contentEl.createEl('pre', { text, cls: 'inbox-log-body' });
      }
    } catch (error) {
      this.contentEl.createEl('p', { text: localizeError(error, 'en') });
    }
  }
}

function bindHomeRowModalKeys(modal: {
  scope?: {
    register(modifiers: string[], key: string, cb: (evt: KeyboardEvent) => boolean | undefined): void;
  };
  inputEl?: HTMLInputElement;
  chooser?: {
    selectedItem: number;
    values?: unknown[];
    setSelectedItem(idx: number, scroll?: boolean): void;
  };
}): void {
  const move = (delta: number, evt?: KeyboardEvent): boolean => {
    evt?.preventDefault();
    if (modal.chooser && typeof modal.chooser.setSelectedItem === 'function') {
      const len = modal.chooser.values?.length ?? 0;
      if (len > 0) {
        const next = (modal.chooser.selectedItem + delta + len) % len;
        modal.chooser.setSelectedItem(next, true);
      }
      return false;
    }
    if (modal.inputEl && typeof KeyboardEvent !== 'undefined') {
      const key = delta > 0 ? 'ArrowDown' : 'ArrowUp';
      modal.inputEl.dispatchEvent(
        new KeyboardEvent('keydown', { key, code: key, bubbles: true, cancelable: true }),
      );
    }
    return false;
  };
  if (modal.scope && typeof modal.scope.register === 'function') {
    modal.scope.register(['Ctrl'], 'j', (evt) => move(1, evt));
    modal.scope.register(['Ctrl'], 'n', (evt) => move(1, evt));
    modal.scope.register(['Ctrl'], 'k', (evt) => move(-1, evt));
    modal.scope.register(['Ctrl'], 'p', (evt) => move(-1, evt));
  }
}

class ReceiptLinkModal extends FuzzySuggestModal<ReceiptLinkItem> {
  items: ReceiptLinkItem[];
  onPick: (item: ReceiptLinkItem) => void;

  constructor(app: App, items: ReceiptLinkItem[], onPick: (item: ReceiptLinkItem) => void) {
    super(app);
    this.items = items;
    this.onPick = onPick;
    this.setPlaceholder('Open receipt artifact, subtask, or log (Enter = #1, Ctrl+J/K = move, or filter)...');
    bindHomeRowModalKeys(this);
  }

  override getItems(): ReceiptLinkItem[] {
    return this.items;
  }

  override getItemText(item: ReceiptLinkItem): string {
    const idx = this.items.indexOf(item) + 1;
    return `${idx}. [${item.group}] ${item.label}`;
  }

  override onChooseItem(item: ReceiptLinkItem): void {
    this.onPick(item);
  }
}

class TaskSwitcherModal extends FuzzySuggestModal<TaskSwitchItem> {
  items: TaskSwitchItem[];
  onPick: (item: TaskSwitchItem) => void;

  constructor(app: App, items: TaskSwitchItem[], onPick: (item: TaskSwitchItem) => void) {
    super(app);
    this.items = items;
    this.onPick = onPick;
    this.setPlaceholder(
      'Switch Inbox task (Enter = next, Ctrl+J/K = move, or type action/done/doing/later/new)...',
    );
    bindHomeRowModalKeys(this);
  }

  override getItems(): TaskSwitchItem[] {
    return this.items;
  }

  override getItemText(item: TaskSwitchItem): string {
    return item.label;
  }

  override onChooseItem(item: TaskSwitchItem): void {
    this.onPick(item);
  }
}

export class InboxObsidianPlugin extends Plugin {
  store!: TaskStore;
  previewLeaf?: WorkspaceLeaf;
  primaryLeaf?: WorkspaceLeaf;
  primaryFile?: VaultFile;
  routing = false;
  submitting = false;
  visibilityStyleEl?: HTMLStyleElement;
  lastVisibilityCss = '';
  originalOpenLinkText?: (
    linktext: string,
    sourcePath: string,
    newLeaf?: unknown,
    openViewState?: unknown,
  ) => Promise<void>;

  workspaceRoots(): string[] {
    const vault = this.app.vault.adapter.getBasePath?.();
    return [...(vault ? [vault] : []), path.join(os.homedir(), 'inbox')];
  }

  primaryContext(absFile: string): TaskRecord | { workspace: WorkspaceRef; dir?: undefined } | undefined {
    if (!absFile) return undefined;
    const workspace = this.store.workspaceFor(absFile);
    if (!workspace) return undefined;
    const physical = real(absFile) || path.resolve(absFile);
    if (
      physical === path.join(workspace.root, 'new.md') ||
      physical === path.join(workspace.root, 'compose.md')
    ) {
      return { workspace };
    }
    let task = this.store.getTask(physical);
    if (!task) {
      this.store.refresh();
      task = this.store.getTask(physical);
    }
    return task;
  }

  async onload(): Promise<void> {
    this.store = new TaskStore(discoverWorkspaces(this.workspaceRoots()));
    this.registerView(PREVIEW_VIEW, (leaf) => new InboxPreviewView(leaf, this));
    registerHtmlPreview(this);

    // 1. Split layout: track the primary Inbox leaf and route secondary files opened in it to the right split.
    this.syncInitialPrimaryLeaf();
    this.registerEvent(
      this.app.workspace.on('file-open', (file: VaultFile | null) => {
        void this.handleFileOpen(file);
      }),
    );
    if (typeof this.app.vault.on === 'function') {
      this.registerEvent(
        this.app.vault.on('rename', (file: VaultFile, oldPath: string) => {
          if (this.primaryFile && (this.primaryFile === file || this.primaryFile.path === oldPath)) {
            this.primaryFile = file;
          }
          this.store.refresh();
        }),
      );
    }

    // 1b. Explicit send: Cmd+S / Cmd+Enter submits new.md or receipt replies immediately
    //     without fighting Obsidian's built-in auto-save.
    if (typeof this.addCommand === 'function') {
      this.addCommand({
        id: 'inbox-send',
        name: 'Send Inbox request or reply',
        hotkeys: [{ modifiers: ['Mod'], key: 'Enter' }],
        editorCheckCallback: (checking: boolean) => {
          const active = this.activeSubmitTarget();
          if (!active) return false;
          if (!checking) {
            void this.submitActiveEditor();
          }
          return true;
        },
      });
      this.addCommand({
        id: 'inbox-open-link',
        name: 'Open receipt artifact or link in split',
        hotkeys: [{ modifiers: ['Mod', 'Shift'], key: 'O' }],
        callback: () => {
          this.openReceiptLinkPicker();
        },
      });
      this.addCommand({
        id: 'inbox-next-task',
        name: 'Switch Inbox task (all statuses)',
        hotkeys: [{ modifiers: ['Mod', 'Shift'], key: 'J' }],
        callback: () => {
          this.openTaskSwitcher();
        },
      });
      this.addCommand({
        id: 'inbox-toggle-pane',
        name: 'Toggle focus between Inbox receipt and preview pane',
        hotkeys: [{ modifiers: ['Mod', 'Shift'], key: 'L' }],
        callback: () => {
          this.toggleReceiptPreviewPane();
        },
      });
    }
    if (typeof this.registerDomEvent === 'function' && typeof document !== 'undefined') {
      this.registerDomEvent(
        document,
        'keydown',
        (evt: KeyboardEvent) => {
          this.handleKeydown(evt);
        },
        true,
      );
    }

    // 2. Beside-link & .inbox/ log preview: intercept link clicks in both Live Preview (openLinkText)
    //    and Reading View (capture-phase click) before Obsidian attempts to create missing dot-folders.
    if (typeof this.registerDomEvent === 'function' && typeof document !== 'undefined') {
      this.registerDomEvent(
        document,
        'click',
        (evt: MouseEvent) => {
          void this.handleLinkClick(evt);
        },
        true,
      );
    }
    if (typeof this.app.workspace.openLinkText === 'function') {
      const original = this.app.workspace.openLinkText.bind(this.app.workspace);
      this.originalOpenLinkText = this.app.workspace.openLinkText;
      this.app.workspace.openLinkText = async (
        linktext: string,
        sourcePath: string,
        newLeaf?: unknown,
        openViewState?: unknown,
      ) => {
        if (await this.handleOpenLinkText(linktext, sourcePath)) return;
        return original(linktext, sourcePath, newLeaf, openViewState);
      };
    }

    // 3. Paste enhancement: images and long plain text become Inbox attachments.
    this.registerEvent(
      this.app.workspace.on(
        'editor-paste',
        (evt: ClipboardEvent, editor: ObsidianEditor, info: { file?: VaultFile | null }) => {
          void this.handleEditorPaste(evt, editor, info?.file);
        },
      ),
    );

    // 4. Workspace visibility: align hidden files/folders with VS Code and Inbox SDK defaults.
    this.syncVisibility();

    if (typeof window !== 'undefined') {
      this.registerInterval(
        window.setInterval(() => {
          this.store.refresh();
          this.syncVisibility();
        }, 5000),
      );
    }
  }

  override onunload(): void {
    if (this.originalOpenLinkText) {
      this.app.workspace.openLinkText = this.originalOpenLinkText;
      this.originalOpenLinkText = undefined;
    }
    this.visibilityStyleEl?.remove();
    this.visibilityStyleEl = undefined;
    this.lastVisibilityCss = '';
  }

  syncVisibility(): string {
    const vault = this.app.vault.adapter.getBasePath?.();
    if (!vault || !this.store.workspaceFor(vault)) return '';
    const entries = resolveWorkspaceHiddenEntries(vault);
    const sortOrder = resolveWorkspaceSortOrder(vault);
    syncObsidianIgnoreFilters(vault, entries);
    const css = buildObsidianExplorerCss(entries, sortOrder);
    if (typeof document !== 'undefined' && document.head) {
      if (!this.visibilityStyleEl) {
        const existing = document.getElementById(VISIBILITY_STYLE_ID);
        if (existing instanceof HTMLStyleElement) {
          this.visibilityStyleEl = existing;
        } else {
          const style = document.createElement('style');
          style.id = VISIBILITY_STYLE_ID;
          document.head.appendChild(style);
          this.visibilityStyleEl = style;
        }
      }
      if (this.lastVisibilityCss !== css) {
        this.visibilityStyleEl.textContent = css;
        this.lastVisibilityCss = css;
      }
    }
    return css;
  }

  currentActiveLeaf(): WorkspaceLeaf | undefined {
    return this.app.workspace.getMostRecentLeaf?.() || undefined;
  }

  syncInitialPrimaryLeaf(): void {
    const activeLeaf = this.currentActiveLeaf();
    const activeFile = activeLeaf?.view?.file as VaultFile | undefined;
    if (!activeLeaf || !activeFile?.path) return;
    const abs = vaultAbsPath(this.app, activeFile.path);
    if (abs && this.primaryContext(abs)) {
      this.primaryLeaf = activeLeaf;
      this.primaryFile = activeFile;
    }
  }

  async handleFileOpen(file: VaultFile | null): Promise<void> {
    if (this.routing || !file?.path) return;
    const abs = vaultAbsPath(this.app, file.path);
    const activeLeaf = this.currentActiveLeaf();
    if (!abs || !activeLeaf) return;
    if (this.primaryContext(abs)) {
      this.primaryLeaf = activeLeaf;
      this.primaryFile = file;
      return;
    }
    if (this.primaryLeaf && activeLeaf === this.primaryLeaf && this.store.workspaceFor(abs)) {
      this.routing = true;
      try {
        const restore = this.primaryFile;
        const right = this.rightLeaf();
        await right.openFile(file, { active: false });
        this.app.workspace.revealLeaf(right);
        if (restore?.path && restore.path !== file.path) {
          const existingRestore = this.app.vault.getAbstractFileByPath(restore.path);
          if (existingRestore) {
            await this.primaryLeaf.openFile(existingRestore, { active: false });
          } else {
            this.primaryFile = undefined;
          }
        }
      } finally {
        this.routing = false;
      }
    }
  }

  activeSubmitTarget(): {
    leaf: WorkspaceLeaf;
    file: VaultFile;
    abs: string;
    editor?: ObsidianEditor;
    context: TaskRecord | { workspace: WorkspaceRef; dir?: undefined };
  } | null {
    const activeLeaf = this.currentActiveLeaf();
    const file = activeLeaf?.view?.file as VaultFile | undefined;
    if (!activeLeaf || !file?.path) return null;
    const abs = vaultAbsPath(this.app, file.path);
    if (!abs) return null;
    const context = this.primaryContext(abs);
    if (!context) return null;
    const editor = activeLeaf?.view?.editor as ObsidianEditor | undefined;
    return { leaf: activeLeaf, file, abs, editor, context };
  }

  handleKeydown(evt: KeyboardEvent): boolean {
    if (evt.defaultPrevented || evt.isComposing || evt.altKey || evt.shiftKey) return false;
    if (!(evt.metaKey || evt.ctrlKey)) return false;
    const key = evt.key.toLowerCase();
    if (key !== 's' && key !== 'enter') return false;
    const target = this.activeSubmitTarget();
    if (!target) return false;
    const text =
      typeof target.editor?.getValue === 'function'
        ? target.editor.getValue()
        : fs.existsSync(target.abs)
          ? fs.readFileSync(target.abs, 'utf8')
          : '';
    const hasContent =
      'dir' in target.context && target.context.dir
        ? Boolean(splitAnswer(text)?.answer)
        : Boolean(extractComposeSubmission(text));
    if (!hasContent) {
      // On Cmd+S with empty reply/body, allow normal Obsidian save (e.g. frontmatter edits).
      return false;
    }
    evt.preventDefault();
    evt.stopPropagation();
    evt.stopImmediatePropagation?.();
    void this.submitActiveEditor();
    return true;
  }

  async submitActiveEditor(): Promise<boolean> {
    if (this.submitting) return false;
    const target = this.activeSubmitTarget();
    if (!target) return false;
    this.submitting = true;
    try {
      const text =
        typeof target.editor?.getValue === 'function'
          ? target.editor.getValue()
          : fs.existsSync(target.abs)
            ? fs.readFileSync(target.abs, 'utf8')
            : '';
      if ('dir' in target.context && target.context.dir) {
        const split = splitAnswer(text);
        if (!split?.answer) return false;
        queueSavedReply(target.context, text);
        const cleared = `${split.head.replace(/\n+$/, '')}\n\n`;
        if (typeof target.editor?.setValue === 'function') {
          target.editor.setValue(cleared);
          if (typeof target.leaf.view?.save === 'function') {
            await target.leaf.view.save();
          }
        }
        new Notice('Inbox: reply sent');
        return true;
      }
      const parsed = extractComposeSubmission(text);
      if (!parsed) return false;
      submitNew(target.context.workspace, parsed.submission);
      const reset = parsed.frontmatter ? `${parsed.frontmatter}\n` : '';
      if (typeof target.editor?.setValue === 'function') {
        target.editor.setValue(reset);
        if (typeof target.leaf.view?.save === 'function') {
          await target.leaf.view.save();
        } else {
          fs.writeFileSync(target.abs, reset, 'utf8');
        }
      } else {
        fs.writeFileSync(target.abs, reset, 'utf8');
      }
      new Notice('Inbox: task submitted');
      return true;
    } catch (error) {
      new Notice(`Inbox: ${localizeError(error, 'en')}`);
      return false;
    } finally {
      this.submitting = false;
    }
  }

  async handleOpenLinkText(linktext: string, sourcePath: string): Promise<boolean> {
    if (!linktext || linktext.startsWith('#') || /^https?:\/\//i.test(linktext)) return false;
    const activeFile = this.currentActiveLeaf()?.view?.file as VaultFile | undefined;
    const source = vaultAbsPath(this.app, sourcePath || activeFile?.path);
    if (!source || !this.store.workspaceFor(source)) return false;
    let link: ReturnType<typeof parseLink>;
    try {
      link = parseLink(normalizeHref(linktext), source, this.store);
    } catch {
      return false;
    }
    await this.openParsedLink(link);
    return true;
  }

  async handleLinkClick(evt: MouseEvent): Promise<void> {
    const target = evt.target as HTMLElement | null;
    const anchor = target?.closest?.('a') as HTMLAnchorElement | null;
    if (!anchor) return;
    const href = anchor.getAttribute('data-href') || anchor.getAttribute('href') || '';
    if (!href || href.startsWith('#') || /^https?:\/\//i.test(href)) return;
    const activeFile = this.currentActiveLeaf()?.view?.file as VaultFile | undefined;
    const source = vaultAbsPath(this.app, activeFile?.path);
    if (!source || !this.store.workspaceFor(source)) return;
    let link: ReturnType<typeof parseLink>;
    try {
      link = parseLink(normalizeHref(href), source, this.store);
    } catch {
      return;
    }
    evt.preventDefault();
    evt.stopPropagation();
    evt.stopImmediatePropagation?.();
    await this.openParsedLink(link);
  }

  async openLinkBeside(href: string, source: string): Promise<void> {
    try {
      await this.openParsedLink(parseLink(normalizeHref(href), source, this.store));
    } catch (error) {
      new Notice(`Inbox: ${localizeError(error, 'en')}`);
    }
  }

  async openParsedLink(link: ReturnType<typeof parseLink>): Promise<void> {
    try {
      if (link.kind === 'web') {
        await shell.openExternal(link.target);
        return;
      }
      if (link.kind === 'task') {
        const vf = vaultFileForAbs(this.app, link.target);
        if (vf && this.primaryLeaf) {
          await this.primaryLeaf.openFile(vf, { active: true });
          return;
        }
      }
      const right = this.rightLeaf();
      const vf = !isRuntimeLog(link.target) ? vaultFileForAbs(this.app, link.target) : null;
      this.routing = true;
      try {
        if (vf) {
          await right.openFile(vf, { active: false });
          this.app.workspace.revealLeaf(right);
          return;
        }
        await right.setViewState({ type: PREVIEW_VIEW, active: false });
        const view = right.view as InboxPreviewView;
        if (view && typeof view.showFile === 'function') {
          await view.showFile(link.target);
        }
        this.app.workspace.revealLeaf(right);
      } finally {
        this.routing = false;
      }
    } catch (error) {
      new Notice(`Inbox: ${localizeError(error, 'en')}`);
    }
  }

  async handleEditorPaste(
    evt: ClipboardEvent,
    editor: ObsidianEditor,
    file: VaultFile | null | undefined,
  ): Promise<boolean> {
    if (evt.defaultPrevented || !evt.clipboardData) return false;
    const targetFile = file || (this.currentActiveLeaf()?.view?.file as VaultFile | undefined);
    if (!targetFile?.path) return false;
    const abs = vaultAbsPath(this.app, targetFile.path);
    const context = this.primaryContext(abs);
    if (!context) return false;

    const files = Array.from(evt.clipboardData.files || []);
    const images = files.filter((f) => Boolean(IMAGE_MIME_EXT[f.type]));
    if (images.length > 0) {
      evt.preventDefault();
      const links: string[] = [];
      for (const img of images) {
        const ext = IMAGE_MIME_EXT[img.type] || 'png';
        const bytes = new Uint8Array(await img.arrayBuffer());
        const stored = createAttachment(context, bytes, img.name || `image.${ext}`);
        links.push(formatAttachmentForFile(abs, stored.path, stored.markdown));
      }
      editor.replaceSelection(links.join('\n'));
      return true;
    }

    const text = evt.clipboardData.getData('text/plain');
    if (isLongPasteText(text, DEFAULT_LONG_TEXT_THRESHOLD)) {
      evt.preventDefault();
      const stored = createAttachment(context, Buffer.from(text, 'utf8'), 'pasted-text.txt');
      editor.replaceSelection(formatAttachmentForFile(abs, stored.path, stored.markdown));
      return true;
    }
    return false;
  }

  activeReceiptSource(): { abs: string; task: TaskRecord; editor?: ObsidianEditor } | null {
    const activeLeaf = this.currentActiveLeaf();
    const activeFile = activeLeaf?.view?.file as VaultFile | undefined;
    if (activeFile?.path) {
      const abs = vaultAbsPath(this.app, activeFile.path);
      const ctx = this.primaryContext(abs);
      if (ctx && 'dir' in ctx && ctx.dir) {
        return { abs, task: ctx, editor: activeLeaf?.view?.editor as ObsidianEditor | undefined };
      }
    }
    if (this.primaryFile?.path) {
      const abs = vaultAbsPath(this.app, this.primaryFile.path);
      const ctx = this.primaryContext(abs);
      if (ctx && 'dir' in ctx && ctx.dir) {
        return { abs, task: ctx, editor: this.primaryLeaf?.view?.editor as ObsidianEditor | undefined };
      }
    }
    return null;
  }

  openReceiptLinkPicker(): boolean {
    const source = this.activeReceiptSource();
    if (!source) {
      new Notice('Inbox: open a task receipt first');
      return false;
    }
    const text =
      typeof source.editor?.getValue === 'function'
        ? source.editor.getValue()
        : fs.existsSync(source.abs)
          ? fs.readFileSync(source.abs, 'utf8')
          : '';
    const items = extractReceiptLinks(text);
    if (items.length === 0) {
      new Notice('Inbox: no links in current receipt');
      return false;
    }
    const modal = new ReceiptLinkModal(this.app, items, (item) => {
      void this.openLinkBeside(item.href, source.abs);
    });
    modal.open();
    return true;
  }

  openTaskSwitcher(): boolean {
    this.store.refresh();
    const base = this.app.vault.adapter.getBasePath?.();
    const vaultWs = base ? this.store.workspaceFor(base) : undefined;
    const candidates = vaultWs
      ? this.store.tasks.filter((t) => t.workspace.root === vaultWs.root)
      : this.store.tasks;
    const current = this.activeReceiptSource()?.task;
    const hasNewFile = Boolean(this.app.vault.getAbstractFileByPath('new.md'));
    const items = listSwitchableTasks(candidates, current?.id, hasNewFile);
    if (items.length === 0) {
      new Notice('Inbox: no active tasks');
      return false;
    }
    const modal = new TaskSwitcherModal(this.app, items, (item) => {
      void this.openSwitchedItem(item, base);
    });
    modal.open();
    return true;
  }

  async openSwitchedItem(item: TaskSwitchItem, base?: string): Promise<void> {
    const livePrimary = this.primaryLeaf?.parent ? this.primaryLeaf : undefined;
    const targetLeaf = livePrimary || this.currentActiveLeaf() || this.app.workspace.getLeaf('tab');
    if (item.kind === 'new') {
      const vf = this.app.vault.getAbstractFileByPath('new.md');
      if (!vf) return;
      this.primaryLeaf = targetLeaf;
      this.primaryFile = vf;
      await targetLeaf.openFile(vf, { active: true });
      this.app.workspace.revealLeaf(targetLeaf);
      return;
    }
    if (!item.task) return;
    const rel = base ? findVisibleTaskRelPath(item.task, base) : '';
    const vf = rel ? this.app.vault.getAbstractFileByPath(rel) : null;
    if (vf) {
      this.primaryLeaf = targetLeaf;
      this.primaryFile = vf;
      await targetLeaf.openFile(vf, { active: true });
      this.app.workspace.revealLeaf(targetLeaf);
      return;
    }
    await this.openLinkBeside(item.task.receipt, item.task.receipt);
  }

  async openNextPendingTask(): Promise<TaskRecord | null> {
    this.store.refresh();
    const base = this.app.vault.adapter.getBasePath?.();
    const vaultWs = base ? this.store.workspaceFor(base) : undefined;
    const candidates = vaultWs
      ? this.store.tasks.filter((t) => t.workspace.root === vaultWs.root)
      : this.store.tasks;
    const current = this.activeReceiptSource()?.task;
    const next = pickNextPendingTask(candidates, current?.id);
    if (!next) {
      new Notice('Inbox: no pending tasks');
      return null;
    }
    if (current && next.id === current.id) {
      new Notice('Inbox: already on the only pending task');
      return next;
    }
    const rel = base ? findVisibleTaskRelPath(next, base) : '';
    const vf = rel ? this.app.vault.getAbstractFileByPath(rel) : null;
    if (vf) {
      const livePrimary = this.primaryLeaf?.parent ? this.primaryLeaf : undefined;
      const targetLeaf = livePrimary || this.currentActiveLeaf() || this.app.workspace.getLeaf('tab');
      this.primaryLeaf = targetLeaf;
      this.primaryFile = vf;
      await targetLeaf.openFile(vf, { active: true });
      this.app.workspace.revealLeaf(targetLeaf);
      return next;
    }
    await this.openLinkBeside(next.receipt, next.receipt);
    return next;
  }

  toggleReceiptPreviewPane(): boolean {
    const livePrimary = this.primaryLeaf?.parent ? this.primaryLeaf : undefined;
    const livePreview = this.previewLeaf?.parent
      ? this.previewLeaf
      : this.app.workspace.getLeavesOfType(PREVIEW_VIEW).find((l) => Boolean(l.parent));
    const active = this.currentActiveLeaf();
    const target = active === livePrimary && livePreview ? livePreview : livePrimary || livePreview;
    if (!target) {
      new Notice('Inbox: no split pane to switch');
      return false;
    }
    if (typeof this.app.workspace.setActiveLeaf === 'function') {
      this.app.workspace.setActiveLeaf(target, { focus: true });
    }
    this.app.workspace.revealLeaf(target);
    return true;
  }

  rightLeaf(): WorkspaceLeaf {
    const primary = this.primaryLeaf || this.currentActiveLeaf();
    const isDistinctSplit = (leaf: WorkspaceLeaf | undefined): leaf is WorkspaceLeaf =>
      Boolean(leaf?.parent && (!primary?.parent || leaf.parent !== primary.parent));

    if (isDistinctSplit(this.previewLeaf)) return this.previewLeaf;
    const existing = this.app.workspace.getLeavesOfType(PREVIEW_VIEW).find(isDistinctSplit);
    if (existing) {
      this.previewLeaf = existing;
      return existing;
    }
    this.previewLeaf = this.app.workspace.getLeaf('split', 'vertical');
    return this.previewLeaf;
  }
}

export default InboxObsidianPlugin;
