import fs from 'node:fs';
import path from 'node:path';
import { shell } from 'electron';
import { ItemView, MarkdownRenderer, type ObsidianElement, type WorkspaceLeaf } from 'obsidian';
import { readReceipt, type TaskAction, type TaskRecord, type TaskStore } from '../../sdk/src/index.ts';
import {
  actionsFor,
  canPreview,
  closestLink,
  errorText,
  GROUPS,
  IMAGE_EXTENSIONS,
  INBOX_ICON_ID,
  logBoundary,
  MAX_IMAGE_BYTES,
  notice,
  PREVIEW_VIEW,
  RECEIPT_VIEW,
  renderLocalImages,
  safeTitle,
  shouldHandleLink,
  statusLabel,
  TASKS_VIEW,
  TEXT_EXTENSIONS,
  t,
  taskGroup,
  wireAttachments,
} from './helpers.ts';
import { NewTaskModal } from './modal.ts';

export interface ObsidianPluginHost {
  store: TaskStore;
  settings: { workspaceRoots: string[]; drafts: Record<string, string> };
  refresh(showError: boolean): Promise<void>;
  openTask(task: TaskRecord, opts?: { rememberHistory?: boolean }): Promise<boolean>;
  action(task: TaskRecord, action: TaskAction): Promise<void>;
  showProgress(task: TaskRecord): Promise<void>;
  openTarget(href: string, source: string, sourceLeaf: WorkspaceLeaf): Promise<void>;
  setDraft(key: string, text: string): void;
  submit(
    task: TaskRecord,
    version: string,
    textarea: HTMLTextAreaElement,
    button: HTMLButtonElement,
    view: ReceiptView,
  ): Promise<void>;
  persist(): Promise<void>;
}

export class TasksView extends ItemView {
  plugin: ObsidianPluginHost;

  constructor(leaf: WorkspaceLeaf, plugin: ObsidianPluginHost) {
    super(leaf);
    this.plugin = plugin;
  }

  override getViewType(): string {
    return TASKS_VIEW;
  }

  override getDisplayText(): string {
    return t('Inbox tasks', 'Inbox 任务');
  }

  override getIcon(): string {
    return INBOX_ICON_ID;
  }

  override async onOpen(): Promise<void> {
    this.render();
  }

  render(): void {
    const el = this.contentEl;
    el.empty();
    el.addClass('inbox-panel');
    const tools = el.createDiv({ cls: 'inbox-panel__row' });
    tools.createEl('button', { text: t('New task', '新建任务') }).onclick = () =>
      new NewTaskModal(this.app, this.plugin).open();
    tools.createEl('button', { text: t('Refresh', '刷新') }).onclick = () => void this.plugin.refresh(true);
    if (!this.plugin.store.workspaces.length) {
      el.createDiv({
        text: t(
          'No Inbox workspace found. Add a folder in plugin settings.',
          '尚未找到 Inbox 工作区。请在插件设置中添加目录。',
        ),
        cls: 'inbox-panel__hint',
      });
      return;
    }
    for (const workspace of this.plugin.store.workspaces) {
      const tasks = this.plugin.store.tasks.filter((task) => task.workspace.root === workspace.root);
      el.createEl('h3', { text: `${workspace.label || workspace.kind} · ${workspace.root}` });
      for (const [status, en, zh] of GROUPS) {
        const rows = tasks.filter((task) => taskGroup(task) === status);
        if (!rows.length) continue;
        el.createDiv({ text: `${t(en, zh)} ${rows.length}`, cls: 'inbox-panel__group' });
        for (const task of rows) {
          const row = el.createDiv({ cls: 'inbox-panel__row' });
          row.createEl('button', { text: safeTitle(task), cls: 'inbox-panel__task' }).onclick = () =>
            void this.plugin.openTask(task);
          const actions = row.createEl('select', {
            attr: { 'aria-label': `${safeTitle(task)} ${t('actions', '操作')}` },
          });
          actions.createEl('option', { text: t('Actions', '操作'), value: '' });
          for (const [name, actionEn, actionZh] of actionsFor(task.status)) {
            actions.createEl('option', { text: t(actionEn, actionZh), value: name });
          }
          actions.onchange = async () => {
            const action = actions.value as TaskAction | '';
            actions.value = '';
            if (action) await this.plugin.action(task, action);
          };
        }
      }
    }
  }
}

export class ReceiptView extends ItemView {
  plugin: ObsidianPluginHost;
  taskKey = '';
  version = '';
  content = '';
  sending = false;
  history: string[] = [];
  statusEl?: ObsidianElement;
  bodyEl?: ObsidianElement;

  constructor(leaf: WorkspaceLeaf, plugin: ObsidianPluginHost) {
    super(leaf);
    this.plugin = plugin;
  }

  override getViewType(): string {
    return RECEIPT_VIEW;
  }

  override getDisplayText(): string {
    return this.taskKey
      ? safeTitle(this.plugin.store.getTask(this.taskKey) || { id: this.taskKey })
      : t('Inbox receipt', 'Inbox 回执');
  }

  override getIcon(): string {
    return 'file-text';
  }

  override async onOpen(): Promise<void> {
    this.contentEl.addClass('inbox-receipt');
    if (this.taskKey) await this.render();
  }

  async show(task: TaskRecord, remember = true): Promise<void> {
    if (remember && this.taskKey && this.taskKey !== task.key) {
      this.history.push(this.taskKey);
      if (this.history.length > 50) this.history.shift();
    }
    this.taskKey = task.key;
    await this.render();
  }

  async goBack(): Promise<void> {
    while (this.history.length) {
      const key = this.history.pop();
      if (!key) continue;
      const task = this.plugin.store.getTask(key);
      if (!task) continue;
      const opened = await this.plugin.openTask(task, { rememberHistory: false });
      if (!opened) this.history.push(key);
      return;
    }
  }

  async refreshContent(): Promise<void> {
    const task = this.plugin.store.getTask(this.taskKey);
    if (!task || !this.bodyEl) return;
    try {
      const receipt = readReceipt(task);
      if (receipt.text === this.content) return;
      this.content = receipt.text;
      this.version = receipt.version;
      this.statusEl?.setText(`Inbox · ${statusLabel(task.status)}`);
      const scroll = this.bodyEl.scrollTop;
      this.bodyEl.empty();
      await MarkdownRenderer.renderMarkdown(receipt.text, this.bodyEl, task.receipt, this.plugin);
      renderLocalImages(this.bodyEl, task.receipt, this.plugin.store);
      this.bodyEl.scrollTop = scroll;
    } catch (error) {
      logBoundary('refresh-receipt', task, 'failed', error);
    }
  }

  async render(): Promise<void> {
    const task = this.plugin.store.getTask(this.taskKey);
    if (!task) return;
    let receipt: ReturnType<typeof readReceipt>;
    try {
      receipt = readReceipt(task);
    } catch (error) {
      this.contentEl.setText(`${t('Failed to read receipt', '读取回执失败')}：${errorText(error)}`);
      logBoundary('read-receipt', task, 'failed', error);
      return;
    }
    this.version = receipt.version;
    this.content = receipt.text;
    const el = this.contentEl;
    el.empty();
    el.createEl('h2', { text: safeTitle(task) });
    this.statusEl = el.createDiv({ text: `Inbox · ${statusLabel(task.status)}`, cls: 'inbox-panel__hint' });
    const toolbar = el.createDiv({ cls: 'inbox-receipt__toolbar' });
    if (this.history.length) {
      toolbar.createEl('button', { text: t('Previous task', '返回上一任务') }).onclick = () =>
        void this.goBack();
    }
    toolbar.createEl('button', { text: t('Refresh receipt', '刷新回执') }).onclick = () => void this.render();
    toolbar.createEl('button', { text: t('View progress', '看进度') }).onclick = () =>
      void this.plugin.showProgress(task);
    const body = el.createDiv({ cls: 'inbox-receipt__body markdown-rendered' });
    this.bodyEl = body;
    await MarkdownRenderer.renderMarkdown(receipt.text, body, task.receipt, this.plugin);
    renderLocalImages(body, task.receipt, this.plugin.store);
    body.addEventListener('click', (event) => {
      const link = closestLink(event.target);
      if (!link) return;
      const href = link.getAttribute('href') || link.getAttribute('data-href');
      if (!href || !shouldHandleLink(link, href, task.receipt, this.plugin.store)) return;
      event.preventDefault();
      event.stopPropagation();
      void this.plugin.openTarget(href, task.receipt, this.leaf);
    });
    el.createEl('label', { text: t('Reply draft', '答复草稿') });
    const reply = el.createEl('textarea', {
      cls: 'inbox-receipt__reply',
      attr: { placeholder: t('Write a reply, then submit it.', '写下答复，点击提交答复后交给后台。') },
    });
    reply.value = this.plugin.settings.drafts[task.key] || '';
    reply.oninput = () => this.plugin.setDraft(task.key, reply.value);
    const restore = el.createEl('button', { text: t('Restore pasted text', '恢复粘贴前文字') });
    wireAttachments(
      reply,
      restore,
      () => task,
      () => this.taskKey === task.key,
    );
    const submit = el.createEl('button', { text: t('Submit reply', '提交答复') });
    submit.onclick = () => void this.plugin.submit(task, this.version, reply, submit, this);
  }
}

export class PreviewView extends ItemView {
  plugin: ObsidianPluginHost;
  file = '';
  line = 0;
  stamp = '';

  constructor(leaf: WorkspaceLeaf, plugin: ObsidianPluginHost) {
    super(leaf);
    this.plugin = plugin;
  }

  override getViewType(): string {
    return PREVIEW_VIEW;
  }

  override getDisplayText(): string {
    return this.file ? path.basename(this.file) : t('Inbox artifact', 'Inbox 产物');
  }

  override getIcon(): string {
    return 'file-search';
  }

  override async onOpen(): Promise<void> {
    this.contentEl.addClass('inbox-preview');
  }

  async refreshProgress(): Promise<void> {
    if (!this.file || path.basename(this.file) !== 'progress.log') return;
    try {
      const stat = fs.statSync(this.file);
      const stamp = `${stat.mtimeMs}:${stat.size}`;
      if (stamp === this.stamp) return;
      const scroll = this.contentEl.scrollTop;
      await this.show(this.file, this.line);
      this.contentEl.scrollTop = scroll;
    } catch (error) {
      logBoundary('refresh-progress', null, 'failed', error);
    }
  }

  async show(file: string, line?: number): Promise<void> {
    this.file = file;
    this.line = line || 0;
    try {
      const stat = fs.statSync(file);
      this.stamp = `${stat.mtimeMs}:${stat.size}`;
    } catch {
      this.stamp = '';
    }
    const el = this.contentEl;
    el.empty();
    el.createEl('h3', { text: path.basename(file) });
    el.createDiv({ text: file, cls: 'inbox-panel__hint' });
    const toolbar = el.createDiv({ cls: 'inbox-receipt__toolbar' });
    toolbar.createEl('button', { text: t('Open in system app', '在系统应用中打开') }).onclick = async () => {
      const error = await shell.openPath(file);
      if (error) notice(`${t('Failed to open file', '打开文件失败')}：${error}`);
    };
    try {
      const stat = fs.statSync(file);
      if (!stat.isFile()) throw new Error(t('Target is not a file', '目标不是文件'));
      const ext = path.extname(file).toLowerCase();
      if (IMAGE_EXTENSIONS.has(ext) && stat.size <= MAX_IMAGE_BYTES) {
        if (ext === '.svg') throw new Error(t('Open SVG in a system app', 'SVG 请在系统应用中打开'));
        const mime =
          ext === '.jpg' || ext === '.jpeg'
            ? 'image/jpeg'
            : ext === '.gif'
              ? 'image/gif'
              : ext === '.webp'
                ? 'image/webp'
                : 'image/png';
        el.createEl('img', {
          attr: {
            src: `data:${mime};base64,${fs.readFileSync(file).toString('base64')}`,
            alt: path.basename(file),
          },
        });
      } else if (TEXT_EXTENSIONS.has(ext) && canPreview(file)) {
        const text = fs.readFileSync(file, 'utf8');
        if (ext === '.md') {
          const markdown = el.createDiv({ cls: 'markdown-rendered' });
          await MarkdownRenderer.renderMarkdown(text, markdown, file, this.plugin);
          renderLocalImages(markdown, file, this.plugin.store);
          markdown.addEventListener('click', (event) => {
            const link = closestLink(event.target);
            if (!link) return;
            const href = link.getAttribute('href') || link.getAttribute('data-href');
            if (!href || !shouldHandleLink(link, href, this.file, this.plugin.store)) return;
            event.preventDefault();
            event.stopPropagation();
            void this.plugin.openTarget(href, this.file, this.leaf);
          });
        } else {
          const pre = el.createEl('pre');
          pre.setText(text);
          if (line) {
            const lines = text.split('\n');
            const index = Math.min(Math.max(0, line - 1), lines.length - 1);
            pre.empty();
            if (index) pre.appendText(`${lines.slice(0, index).join('\n')}\n`);
            const marked = pre.createSpan({ text: lines[index] ?? '', cls: 'inbox-preview__line' });
            if (index < lines.length - 1) pre.appendText(`\n${lines.slice(index + 1).join('\n')}`);
            requestAnimationFrame(() => {
              if (marked.isConnected) marked.scrollIntoView({ block: 'center', inline: 'nearest' });
            });
          }
        }
      } else {
        el.createDiv({
          text: t('Open this file in a system app.', '此文件可用系统应用打开。'),
          cls: 'inbox-panel__hint',
        });
      }
    } catch (error) {
      el.createDiv({ text: `${t('Preview unavailable', '无法预览')}：${errorText(error)}` });
    }
  }
}
