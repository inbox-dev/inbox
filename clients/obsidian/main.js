'use strict';

const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { shell } = require('electron');
const { Plugin, ItemView, Modal, PluginSettingTab, Setting, MarkdownRenderer, Notice, moment, addIcon } = require('obsidian');
const core = require('../sdk');

const INBOX_ICON_ID = 'inbox-emblem';
const INBOX_ICON_SVG = '<path d="M21 12.5H60.4A4.2 4.2 0 0 1 64.6 16.7V23.3H34.6A7.5 7.5 0 0 0 27.1 30.8V70.8H21A4.2 4.2 0 0 1 16.7 66.7V16.7A4.2 4.2 0 0 1 21 12.5Z" fill="currentColor" fill-opacity="0.32"/><path d="M35.4 27.1H77.1A4.2 4.2 0 0 1 81.3 31.3V70L63.8 87.5H35.4A4.2 4.2 0 0 1 31.3 83.3V31.3A4.2 4.2 0 0 1 35.4 27.1Z" fill="none" stroke="currentColor" stroke-width="6.8" stroke-linejoin="round"/><path d="M63.8 87.5V73.3A3.3 3.3 0 0 1 67.1 70H81.3" fill="none" stroke="currentColor" stroke-width="6.8" stroke-linecap="round" stroke-linejoin="round"/>';
const TASKS_VIEW = 'inbox-tasks';
const RECEIPT_VIEW = 'inbox-receipt';
const PREVIEW_VIEW = 'inbox-preview';
const GROUPS = [
  ['needs-you', 'Needs you', '待处理'], ['your-todo', 'Your to-do', '待你操作'], ['running', 'Running', '进行中'],
  ['later', 'Later', '暂缓'], ['review', 'Review', '完成待看'], ['closed', 'Closed', '已归档'],
];
function language() {
  const selected = moment?.locale() || globalThis.navigator?.language;
  return /^zh(?:-|$)/i.test(selected || '') ? 'zh' : 'en';
}
function t(en, zh) { return language() === 'zh' ? zh : en; }
function statusLabel(status) {
  const group = GROUPS.find(([name]) => name === status);
  return group ? t(group[1], group[2]) : status;
}
const TEXT_EXTENSIONS = new Set(['.md', '.txt', '.json', '.yaml', '.yml', '.js', '.ts', '.py', '.go', '.html', '.css', '.log', '.sh', '.csv']);
const IMAGE_EXTENSIONS = new Set(['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg']);
const MAX_PREVIEW_BYTES = 2 * 1024 * 1024;
const MAX_IMAGE_BYTES = 8 * 1024 * 1024;
const ACTIONS = [
  ['later', 'Later', '暂缓'], ['now', 'Resume', '继续'], ['stop', 'Stop', '停止'], ['close', 'Close', '关闭'], ['restore', 'Restore', '恢复'],
];
function actionsFor(status) {
  if (status === 'running') return ACTIONS.filter(([name]) => name === 'stop');
  if (status === 'later') return ACTIONS.filter(([name]) => name === 'now');
  if (status === 'closed') return ACTIONS.filter(([name]) => name === 'restore');
  return ACTIONS.filter(([name]) => name === 'later' || name === 'close');
}

function tidyRoots(value) {
  return [...new Set((Array.isArray(value) ? value : []).map(v => String(v || '').trim()).filter(Boolean).map(v =>
    v === '~' ? os.homedir() : v.startsWith('~/') ? path.join(os.homedir(), v.slice(2)) : path.resolve(v)))];
}
function safeTitle(task) { return task.title || task.id; }
function taskGroup(task) { return task.status === 'needs-you' && task.fault ? 'needs-you' : task.status; }
function errorText(error) { return core.localizeError?.(error, language()) || (error instanceof Error ? error.message : String(error)); }
function notice(message) { new Notice(`Inbox: ${message}`); }
function logBoundary(name, task, outcome, error) {
  const fields = { boundary: name, workspace: task?.workspace?.kind, task: task?.id, outcome };
  if (error) fields.reason = errorText(error);
  if (error) console.error('Inbox', fields); else console.info('Inbox', fields);
}
function closestLink(target) { return target?.closest?.('a[href],a[data-href]'); }
function shouldHandleLink(link, href, source, store) {
  if (!href || href.startsWith('#')) return false;
  if (/^(?:file:\/\/|https?:\/\/|\/)/i.test(href)) return true;
  if (source && store) {
    try { return ['file', 'task'].includes(core.parseLink(href, source, store).kind); }
    catch { /* An explicit file reference should show a useful error below. */ }
  }
  if (href.startsWith('./') || href.startsWith('../') || href.includes('/') || path.extname(href)) return true;
  return !link.classList?.contains('internal-link');
}
function canPreview(file) {
  try { return fs.statSync(file).isFile() && fs.statSync(file).size <= MAX_PREVIEW_BYTES; }
  catch { return false; }
}
function insertReplyText(textarea, inserted) {
  const old = textarea.value;
  const start = textarea.selectionStart, end = textarea.selectionEnd;
  textarea.focus();
  textarea.setRangeText(inserted, start, end, 'end');
  textarea.dispatchEvent(new Event('input', { bubbles: true }));
  return old;
}
function wireAttachments(textarea, restore, contextFor, stillCurrent) {
  restore.style.display = 'none';
  const attach = async (files, longText) => {
    const previous = textarea.value, context = contextFor();
    if (!context) { notice(t('Select a workspace', '请选择工作区')); return; }
    try {
      if (!context.dir) throw new Error(t('Submit the task before adding attachments to its receipt.', '请先提交任务，再在回执中添加附件。'));
      const links = [];
      if (longText) links.push(core.createAttachment(context, Buffer.from(longText, 'utf8'), 'pasted-text.txt').markdown);
      for (const file of files) links.push(core.createAttachment(context, Buffer.from(await file.arrayBuffer()), file.name || 'image.png').markdown);
      if (!textarea.isConnected || !stillCurrent(context)) return;
      insertReplyText(textarea, links.join('\n'));
      restore.style.display = '';
      restore.onclick = () => { textarea.value = previous; textarea.dispatchEvent(new Event('input', { bubbles: true })); restore.style.display = 'none'; };
      logBoundary('attach', context.dir ? context : {workspace: context}, 'inserted');
    } catch (error) {
      if (longText && textarea.isConnected && stillCurrent(context)) insertReplyText(textarea, longText);
      logBoundary('attach', context.dir ? context : {workspace: context}, 'failed', error);
      notice(`${t('Attachment was not inserted. Original text kept', '附件未插入，原文保留')}：${errorText(error)}`);
    }
  };
  textarea.addEventListener('paste', event => {
    const files = [...(event.clipboardData?.files || [])];
    if (files.length) { event.preventDefault(); void attach(files); return; }
    const text = event.clipboardData?.getData('text/plain') || '';
    if ([...text].length > 100) { event.preventDefault(); void attach([], text); }
  });
  textarea.addEventListener('dragover', event => { if (event.dataTransfer?.files?.length) event.preventDefault(); });
  textarea.addEventListener('drop', event => {
    const files = [...(event.dataTransfer?.files || [])];
    if (files.length) { event.preventDefault(); void attach(files); }
  });
}
function vaultFile(app, absolute) {
  const adapter = app.vault.adapter;
  const root = typeof adapter.getBasePath === 'function' ? adapter.getBasePath() : undefined;
  if (!root) return null;
  const relative = path.relative(root, absolute);
  if (!relative || relative === '..' || relative.startsWith(`..${path.sep}`) || path.isAbsolute(relative)) return null;
  const file = app.vault.getAbstractFileByPath(relative.split(path.sep).join('/'));
  return file && file.extension ? file : null;
}
function renderLocalImages(container, source, store) {
  for (const image of container.querySelectorAll('img[src]')) {
    const raw = image.getAttribute('src');
    if (!raw || raw.startsWith('data:') || raw.startsWith('app:')) continue;
    try {
      const resolved = core.parseLink(raw, source, store);
      if (resolved.kind !== 'file') continue;
      const file = resolved.target, ext = path.extname(file).toLowerCase();
      if (!IMAGE_EXTENSIONS.has(ext) || ext === '.svg') continue;
      if (fs.statSync(file).size > MAX_IMAGE_BYTES) continue;
      const mime = ext === '.jpg' || ext === '.jpeg' ? 'image/jpeg' : ext === '.gif' ? 'image/gif' : ext === '.webp' ? 'image/webp' : 'image/png';
      image.setAttribute('src', `data:${mime};base64,${fs.readFileSync(file).toString('base64')}`);
    } catch { /* Keep the original link visible if a local image has moved. */ }
  }
}

class TasksView extends ItemView {
  constructor(leaf, plugin) { super(leaf); this.plugin = plugin; }
  getViewType() { return TASKS_VIEW; }
  getDisplayText() { return t('Inbox tasks', 'Inbox 任务'); }
  getIcon() { return INBOX_ICON_ID; }
  async onOpen() { this.render(); }
  render() {
    const el = this.contentEl;
    el.empty(); el.addClass('inbox-panel');
    const tools = el.createDiv({ cls: 'inbox-panel__row' });
    tools.createEl('button', { text: t('New task', '新建任务') }).onclick = () => new NewTaskModal(this.app, this.plugin).open();
    tools.createEl('button', { text: t('Refresh', '刷新') }).onclick = () => this.plugin.refresh(true);
    if (!this.plugin.store.workspaces.length) {
      el.createDiv({ text: t('No Inbox workspace found. Add a folder in plugin settings.', '尚未找到 Inbox 工作区。请在插件设置中添加目录。'), cls: 'inbox-panel__hint' });
      return;
    }
    for (const workspace of this.plugin.store.workspaces) {
      const tasks = this.plugin.store.tasks.filter(t => t.workspace.root === workspace.root);
      el.createEl('h3', { text: `${workspace.label || workspace.kind} · ${workspace.root}` });
      for (const [status, en, zh] of GROUPS) {
        const rows = tasks.filter(t => taskGroup(t) === status);
        if (!rows.length) continue;
        el.createDiv({ text: `${t(en, zh)} ${rows.length}`, cls: 'inbox-panel__group' });
        for (const task of rows) {
          const row = el.createDiv({ cls: 'inbox-panel__row' });
          row.createEl('button', { text: safeTitle(task), cls: 'inbox-panel__task' }).onclick = () => this.plugin.openTask(task);
          const actions = row.createEl('select', { attr: { 'aria-label': `${safeTitle(task)} ${t('actions', '操作')}` } });
          actions.createEl('option', { text: t('Actions', '操作'), value: '' });
          for (const [name, en, zh] of actionsFor(task.status)) actions.createEl('option', { text: t(en, zh), value: name });
          actions.onchange = async () => {
            const action = actions.value; actions.value = '';
            if (action) await this.plugin.action(task, action);
          };
        }
      }
    }
  }
}

class ReceiptView extends ItemView {
  constructor(leaf, plugin) { super(leaf); this.plugin = plugin; this.taskKey = ''; this.version = ''; this.content = ''; this.sending = false; this.history = []; }
  getViewType() { return RECEIPT_VIEW; }
  getDisplayText() { return this.taskKey ? safeTitle(this.plugin.store.getTask(this.taskKey) || {id: this.taskKey}) : t('Inbox receipt', 'Inbox 回执'); }
  getIcon() { return 'file-text'; }
  async onOpen() { this.contentEl.addClass('inbox-receipt'); if (this.taskKey) await this.render(); }
  async show(task, remember = true) {
    if (remember && this.taskKey && this.taskKey !== task.key) {
      this.history.push(this.taskKey);
      if (this.history.length > 50) this.history.shift();
    }
    this.taskKey = task.key;
    await this.render();
  }
  async goBack() {
    while (this.history.length) {
      const key = this.history.pop();
      const task = this.plugin.store.getTask(key);
      if (!task) continue;
      const opened = await this.plugin.openTask(task, { rememberHistory: false });
      if (!opened) this.history.push(key);
      return;
    }
  }
  async refreshContent() {
    const task = this.plugin.store.getTask(this.taskKey);
    if (!task || !this.bodyEl) return;
    try {
      const receipt = core.readReceipt(task);
      if (receipt.text === this.content) return;
      this.content = receipt.text; this.version = receipt.version;
      this.statusEl?.setText(`Inbox · ${statusLabel(task.status)}`);
      const scroll = this.bodyEl.scrollTop;
      this.bodyEl.empty();
      await MarkdownRenderer.renderMarkdown(receipt.text, this.bodyEl, task.receipt, this.plugin);
      renderLocalImages(this.bodyEl, task.receipt, this.plugin.store);
      this.bodyEl.scrollTop = scroll;
    } catch (error) { logBoundary('refresh-receipt', task, 'failed', error); }
  }
  async render() {
    const task = this.plugin.store.getTask(this.taskKey);
    if (!task) return;
    let receipt;
    try { receipt = core.readReceipt(task); }
    catch (error) { this.contentEl.setText(`${t('Failed to read receipt', '读取回执失败')}：${errorText(error)}`); logBoundary('read-receipt', task, 'failed', error); return; }
    this.version = receipt.version;
    this.content = receipt.text;
    const el = this.contentEl; el.empty();
    el.createEl('h2', { text: safeTitle(task) });
    this.statusEl = el.createDiv({ text: `Inbox · ${statusLabel(task.status)}`, cls: 'inbox-panel__hint' });
    const toolbar = el.createDiv({ cls: 'inbox-receipt__toolbar' });
    if (this.history.length) toolbar.createEl('button', { text: t('Previous task', '返回上一任务') }).onclick = () => this.goBack();
    toolbar.createEl('button', { text: t('Refresh receipt', '刷新回执') }).onclick = () => this.render();
    toolbar.createEl('button', { text: t('View progress', '看进度') }).onclick = () => this.plugin.showProgress(task);
    const body = el.createDiv({ cls: 'inbox-receipt__body markdown-rendered' });
    this.bodyEl = body;
    await MarkdownRenderer.renderMarkdown(receipt.text, body, task.receipt, this.plugin);
    renderLocalImages(body, task.receipt, this.plugin.store);
    body.addEventListener('click', event => {
      const link = closestLink(event.target);
      if (!link) return;
      const href = link.getAttribute('href') || link.getAttribute('data-href');
      if (!shouldHandleLink(link, href, task.receipt, this.plugin.store)) return;
      event.preventDefault(); event.stopPropagation();
      void this.plugin.openTarget(href, task.receipt, this.leaf);
    });
    el.createEl('label', { text: t('Reply draft', '答复草稿') });
    const reply = el.createEl('textarea', { cls: 'inbox-receipt__reply', attr: { placeholder: t('Write a reply, then submit it.', '写下答复，点击提交答复后交给后台。') } });
    reply.value = this.plugin.settings.drafts[task.key] || '';
    reply.oninput = () => this.plugin.setDraft(task.key, reply.value);
    const restore = el.createEl('button', { text: t('Restore pasted text', '恢复粘贴前文字') });
    wireAttachments(reply, restore, () => task, () => this.taskKey === task.key);
    const submit = el.createEl('button', { text: t('Submit reply', '提交答复') });
    submit.onclick = () => this.plugin.submit(task, this.version, reply, submit, this);
  }
}

class PreviewView extends ItemView {
  constructor(leaf, plugin) { super(leaf); this.plugin = plugin; this.file = ''; this.line = 0; }
  getViewType() { return PREVIEW_VIEW; }
  getDisplayText() { return this.file ? path.basename(this.file) : t('Inbox artifact', 'Inbox 产物'); }
  getIcon() { return 'file-search'; }
  async onOpen() { this.contentEl.addClass('inbox-preview'); }
  async refreshProgress() {
    if (!this.file || path.basename(this.file) !== 'progress.log') return;
    try {
      const stat = fs.statSync(this.file);
      const stamp = `${stat.mtimeMs}:${stat.size}`;
      if (stamp === this.stamp) return;
      const scroll = this.contentEl.scrollTop;
      await this.show(this.file, this.line);
      this.contentEl.scrollTop = scroll;
    } catch (error) { logBoundary('refresh-progress', null, 'failed', error); }
  }
  async show(file, line) {
    this.file = file; this.line = line || 0;
    try { const stat = fs.statSync(file); this.stamp = `${stat.mtimeMs}:${stat.size}`; }
    catch { this.stamp = ''; }
    const el = this.contentEl; el.empty();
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
        const mime = ext === '.svg' ? 'image/svg+xml' : ext === '.jpg' ? 'image/jpeg' : ext === '.jpeg' ? 'image/jpeg' : ext === '.gif' ? 'image/gif' : ext === '.webp' ? 'image/webp' : 'image/png';
        if (ext === '.svg') throw new Error(t('Open SVG in a system app', 'SVG 请在系统应用中打开'));
        el.createEl('img', { attr: { src: `data:${mime};base64,${fs.readFileSync(file).toString('base64')}`, alt: path.basename(file) } });
      } else if (TEXT_EXTENSIONS.has(ext) && canPreview(file)) {
        const text = fs.readFileSync(file, 'utf8');
        if (ext === '.md') {
          const markdown = el.createDiv({ cls: 'markdown-rendered' });
          await MarkdownRenderer.renderMarkdown(text, markdown, file, this.plugin);
          renderLocalImages(markdown, file, this.plugin.store);
          markdown.addEventListener('click', event => {
            const link = closestLink(event.target);
            if (!link) return;
            const href = link.getAttribute('href') || link.getAttribute('data-href');
            if (!shouldHandleLink(link, href, this.file, this.plugin.store)) return;
            event.preventDefault(); event.stopPropagation();
            void this.plugin.openTarget(href, this.file, this.leaf);
          });
        }
        else {
          const pre = el.createEl('pre'); pre.setText(text);
          if (line) {
            const lines = text.split('\n');
            const index = Math.min(Math.max(0, line - 1), lines.length - 1);
            pre.empty();
            if (index) pre.appendText(`${lines.slice(0, index).join('\n')}\n`);
            const marked = pre.createSpan({ text: lines[index], cls: 'inbox-preview__line' });
            if (index < lines.length - 1) pre.appendText(`\n${lines.slice(index + 1).join('\n')}`);
            requestAnimationFrame(() => { if (marked.isConnected) marked.scrollIntoView({ block: 'center', inline: 'nearest' }); });
          }
        }
      } else el.createDiv({ text: t('Open this file in a system app.', '此文件可用系统应用打开。'), cls: 'inbox-panel__hint' });
    } catch (error) { el.createDiv({ text: `${t('Preview unavailable', '无法预览')}：${errorText(error)}` }); }
  }
}

class NewTaskModal extends Modal {
  constructor(app, plugin) { super(app); this.plugin = plugin; this.attachments = []; this.staging = 0; this.closed = false; }
  onOpen() {
    this.closed = false;
    this.contentEl.empty(); this.contentEl.createEl('h2', { text: t('New Inbox task', '新建 Inbox 任务') });
    const workspaces = this.plugin.store.workspaces;
    if (!workspaces.length) { this.contentEl.setText(t('Add a workspace folder in plugin settings first.', '先在插件设置中添加工作区目录。')); return; }
    const select = this.contentEl.createEl('select');
    for (const workspace of workspaces) select.createEl('option', { text: `${workspace.label || workspace.kind} · ${workspace.root}`, value: workspace.root });
    const input = this.contentEl.createEl('textarea', { cls: 'inbox-receipt__reply', attr: { placeholder: t('Describe the task', '写下要委托的事') } });
    const pending = this.contentEl.createDiv({ cls: 'inbox-panel__attachments' });
    const renderPending = () => {
      pending.empty();
      for (const attachment of this.attachments) {
        const row = pending.createDiv({ cls: 'inbox-panel__row' });
        row.createSpan({ text: `${attachment.name} (${t('staged until submission', '暂存，提交任务时一并收取')})` });
        row.createEl('button', { text: attachment.longText ? t('Restore text', '恢复原文') : t('Remove', '移除') }).onclick = () => {
          this.attachments = this.attachments.filter(item => item !== attachment);
          if (attachment.longText) insertReplyText(input, attachment.bytes.toString('utf8'));
          renderPending();
        };
      }
    };
    const button = this.contentEl.createEl('button', { text: t('Submit task', '提交任务') });
    const stageFiles = async files => {
      this.staging++; button.disabled = true;
      try {
        const staged = [];
        for (const file of files) staged.push({ name: file.name || 'image.png', bytes: Buffer.from(await file.arrayBuffer()) });
        if (!this.closed) { this.attachments.push(...staged); renderPending(); }
      } catch (error) { notice(`${t('Could not stage attachment. Original file remains in the clipboard or drag source', '附件暂存失败，原文件仍在剪贴板或拖放来源')}：${errorText(error)}`); }
      finally { this.staging--; if (!this.closed) button.disabled = this.staging > 0; }
    };
    input.addEventListener('paste', event => {
      const files = [...(event.clipboardData?.files || [])];
      if (files.length) { event.preventDefault(); void stageFiles(files); return; }
      const text = event.clipboardData?.getData('text/plain') || '';
      if ([...text].length > 100) {
        event.preventDefault();
        this.attachments.push({ name: 'pasted-text.txt', bytes: Buffer.from(text, 'utf8'), longText: true });
        renderPending();
      }
    });
    input.addEventListener('dragover', event => { if (event.dataTransfer?.files?.length) event.preventDefault(); });
    input.addEventListener('drop', event => {
      const files = [...(event.dataTransfer?.files || [])];
      if (files.length) { event.preventDefault(); void stageFiles(files); }
    });
    button.onclick = () => {
      if (!input.value.trim()) { notice(t('Enter a task description', '请输入任务内容')); return; }
      if (this.staging) { notice(t('Attachments are still being staged', '附件还在暂存，请稍候')); return; }
      const workspace = workspaces.find(w => w.root === select.value);
      button.disabled = true;
      try {
        const result = core.submitNew(workspace, input.value, { attachments: this.attachments });
        logBoundary('submit-new', {workspace}, result.state || 'written');
        notice(t('Task submitted. Waiting for Inbox to start it.', '已写入收件入口，等待后台确认启动')); this.close(); void this.plugin.refresh(true);
      } catch (error) { button.disabled = false; logBoundary('submit-new', {workspace}, 'failed', error); notice(`${t('Submission failed', '提交失败')}：${errorText(error)}`); }
    };
  }
  onClose() { this.closed = true; this.attachments = []; }
}

class InboxSettings extends PluginSettingTab {
  constructor(app, plugin) { super(app, plugin); this.plugin = plugin; }
  display() {
    this.containerEl.empty();
    new Setting(this.containerEl).setName(t('Workspace folders', '工作区目录')).setDesc(t('One Inbox folder per line. Empty uses the default folder and current vault.', '每行一个 Inbox 目录。留空时查找默认目录和当前 Vault。')).addTextArea(text => {
      text.setValue((this.plugin.settings.workspaceRoots || []).join('\n'));
      text.onChange(async value => {
        this.plugin.settings.workspaceRoots = tidyRoots(value.split(/\r?\n/));
        await this.plugin.persist(); await this.plugin.refresh(true);
      });
    });
  }
}

class InboxObsidianPlugin extends Plugin {
  workspaceRoots() {
    const vault = this.app.vault.adapter.getBasePath?.();
    return [...this.settings.workspaceRoots, ...(vault ? [vault] : []), path.join(os.homedir(), 'inbox')];
  }
  async onload() {
    const saved = await this.loadData();
    this.settings = { workspaceRoots: tidyRoots(saved?.workspaceRoots), drafts: saved?.drafts || {} };
    this.saveQueue = Promise.resolve(); this.draftTimer = null; this.activeRequest = 0;
    this.intentLeaf = null; this.internalNavigationDepth = 0; this.intentFile = null;
    this.store = new core.TaskStore(core.discoverWorkspaces(this.workspaceRoots()));
    this.store.refresh();
    if (typeof addIcon === 'function') addIcon(INBOX_ICON_ID, INBOX_ICON_SVG);
    this.registerView(TASKS_VIEW, leaf => new TasksView(leaf, this));
    this.registerView(RECEIPT_VIEW, leaf => new ReceiptView(leaf, this));
    this.registerView(PREVIEW_VIEW, leaf => new PreviewView(leaf, this));
    this.addSettingTab(new InboxSettings(this.app, this));
    this.addRibbonIcon(INBOX_ICON_ID, t('Open Inbox tasks', '打开 Inbox 任务'), () => this.showTasks());
    this.addCommand({ id: 'open-tasks', name: t('Open task list', '打开任务列表'), callback: () => this.showTasks() });
    this.addCommand({ id: 'new-task', name: t('New task', '新建任务'), callback: () => new NewTaskModal(this.app, this).open() });
    this.addCommand({ id: 'back-task', name: t('Previous task', '返回上一任务'), callback: () => {
      const view = this.app.workspace.activeLeaf?.view;
      if (view instanceof ReceiptView) void view.goBack();
    }});
    this.registerEvent(this.app.workspace.on('active-leaf-change', leaf => this.cancelOnLeafChange(leaf)));
    this.registerEvent(this.app.workspace.on('file-open', file => {
      if (this.internalNavigationDepth || !this.intentLeaf) return;
      if (file?.path && file.path === this.intentFile) return;
      this.activeRequest++;
      this.intentLeaf = null;
    }));
    this.registerInterval(window.setInterval(() => void this.refresh(false), 3000));
    logBoundary('activate', null, 'ready');
  }
  async onunload() { if (this.draftTimer) clearTimeout(this.draftTimer); await this.persist(); }
  cancelOnLeafChange(leaf) {
    if (this.internalNavigationDepth || leaf === this.intentLeaf) return;
    this.activeRequest++;
    this.intentLeaf = null;
  }
  internalNavigate(callback) {
    this.internalNavigationDepth++;
    try { return callback(); }
    finally { this.internalNavigationDepth--; }
  }
  finishNavigation(request) {
    if (request === this.activeRequest) { this.intentLeaf = null; this.intentFile = null; }
  }
  persist() { this.saveQueue = this.saveQueue.catch(() => {}).then(() => this.saveData(this.settings)); return this.saveQueue; }
  setDraft(key, text) {
    if (text) this.settings.drafts[key] = text; else delete this.settings.drafts[key];
    if (this.draftTimer) clearTimeout(this.draftTimer);
    this.draftTimer = setTimeout(() => { this.draftTimer = null; void this.persist(); }, 250);
  }
  async refresh(showError) {
    try {
      const roots = core.discoverWorkspaces(this.workspaceRoots());
      const signature = list => list.map(w => `${w.kind}:${w.root}`).join('|');
      if (signature(this.store.workspaces) !== signature(roots)) this.store = new core.TaskStore(roots);
      const before = this.store.tasks.map(t => `${t.key}:${t.status}:${t.updated}`).join('|');
      this.store.refresh();
      const after = this.store.tasks.map(t => `${t.key}:${t.status}:${t.updated}`).join('|');
      if (showError || before !== after) {
        for (const leaf of this.app.workspace.getLeavesOfType(TASKS_VIEW)) leaf.view.render();
        for (const leaf of this.app.workspace.getLeavesOfType(RECEIPT_VIEW)) await leaf.view.refreshContent();
        logBoundary('refresh', null, 'changed');
      }
      for (const leaf of this.app.workspace.getLeavesOfType(PREVIEW_VIEW)) await leaf.view.refreshProgress();
    } catch (error) { logBoundary('refresh', null, 'failed', error); if (showError) notice(`${t('Refresh failed', '刷新失败')}：${errorText(error)}`); }
  }
  async showTasks() {
    const leaf = this.app.workspace.getLeavesOfType(TASKS_VIEW)[0] || this.app.workspace.getLeftLeaf(false);
    if (!leaf) { notice(t('Could not open task panel', '无法创建任务面板')); return; }
    await leaf.setViewState({ type: TASKS_VIEW, active: true });
    this.app.workspace.revealLeaf(leaf);
  }
  async openTask(original, { rememberHistory = true } = {}) {
    const request = ++this.activeRequest;
    const task = this.store.getTask(original.key) || original;
    this.intentLeaf = null; this.intentFile = null;
    logBoundary('open-task', task, 'start');
    try {
      const existing = this.app.workspace.getLeavesOfType(RECEIPT_VIEW)[0];
      const leaf = existing || this.internalNavigate(() => this.app.workspace.getLeaf('split', 'vertical'));
      this.intentLeaf = leaf;
      if (request !== this.activeRequest) return false;
      if (!existing) await leaf.setViewState({ type: RECEIPT_VIEW, active: true });
      if (request !== this.activeRequest) return false;
      this.internalNavigate(() => this.app.workspace.setActiveLeaf(leaf, { focus: true }));
      await leaf.view.show(task, rememberHistory);
      if (request !== this.activeRequest || this.app.workspace.activeLeaf !== leaf) return false;
      logBoundary('open-task', task, 'done');
      return true;
    } catch (error) { logBoundary('open-task', task, 'failed', error); notice(`${t('Could not open receipt', '打开回执失败')}：${errorText(error)}`); return false; }
    finally { this.finishNavigation(request); }
  }
  async showProgress(task) {
    if (!task.progress || !fs.existsSync(task.progress)) { notice(t('This task has no progress log yet', '这条任务还没有进度记录')); return; }
    await this.openFile(task.progress, undefined, this.app.workspace.activeLeaf);
  }
  async openTarget(href, source, sourceLeaf) {
    const request = ++this.activeRequest;
    let target;
    try { target = core.parseLink(href, source, this.store); }
    catch (error) { logBoundary('open-target', this.store.getTask(source), 'failed', error); notice(`${t('Could not open link', '链接无法打开')}：${errorText(error)}`); return; }
    if (!target) { notice(t('Could not open link', '链接无法打开')); return; }
    if (target.kind === 'web') {
      await shell.openExternal(target.target); return;
    }
    if (request !== this.activeRequest || this.app.workspace.activeLeaf !== sourceLeaf) return;
    if (target.kind === 'task') { await this.openTask(target.task || this.store.getTask(target.target)); return; }
    await this.openFile(target.target, target.line, sourceLeaf, request);
  }
  async openFile(file, line, sourceLeaf, request = ++this.activeRequest) {
    try {
      if (!file || !fs.existsSync(file)) { notice(t('Target file was not found', '找不到目标文件')); return; }
      if (request !== this.activeRequest || (sourceLeaf && this.app.workspace.activeLeaf !== sourceLeaf)) return;
      const existing = this.previewLeaf?.parent ? this.previewLeaf : this.app.workspace.getLeavesOfType(PREVIEW_VIEW)[0];
      const leaf = existing || this.internalNavigate(() => this.app.workspace.getLeaf('split', 'vertical'));
      this.previewLeaf = leaf; this.intentLeaf = leaf;
      if (request !== this.activeRequest) return;
      const native = vaultFile(this.app, file);
      this.intentFile = native?.path || null;
      if (native) await leaf.openFile(native, { active: false, ...(line ? { eState: { line: Math.max(0, line - 1) } } : {}) });
      else {
        await leaf.setViewState({ type: PREVIEW_VIEW, active: false });
        if (request !== this.activeRequest) return;
        await leaf.view.show(file, line);
      }
      if (request !== this.activeRequest) return;
      if (sourceLeaf && this.app.workspace.activeLeaf === leaf) this.internalNavigate(() => this.app.workspace.setActiveLeaf(sourceLeaf, { focus: true }));
      logBoundary('open-file', this.store.getTask(sourceLeaf?.view?.taskKey), 'done');
    } finally { this.finishNavigation(request); }
  }
  async submit(task, version, textarea, button, view) {
    if (view.sending) return;
    const text = textarea.value.trim();
    if (!text) { notice(t('Write a reply first', '请先写答复')); return; }
    view.sending = true; button.disabled = true;
    logBoundary('submit-reply', task, 'start');
    try {
      this.store.refresh();
      const current = this.store.getTask(task.key);
      if (!current) throw new Error(t('Task moved. Refresh the list and retry.', '任务已移走，请刷新列表后重试'));
      const result = core.submitReply(current, text, { expectedVersion: version });
      this.setDraft(task.key, ''); await this.persist();
      textarea.value = '';
      logBoundary('submit-reply', task, result.state || 'queued');
      notice(t('Reply queued for Inbox', '答复已提交，等待后台处理'));
    } catch (error) {
      logBoundary('submit-reply', task, 'failed', error);
      notice(`${t('Reply kept. Review and retry', '答复仍保留，请检查后重试')}：${errorText(error)}`);
    } finally { view.sending = false; button.disabled = false; }
  }
  async action(task, action) {
    try {
      this.store.refresh();
      const current = this.store.getTask(task.key);
      if (!current) throw new Error(t('Task moved. Refresh the list and retry.', '任务已移走，请刷新列表后重试'));
      const result = core.performAction(current, action);
      logBoundary('task-action', task, result.state || 'submitted');
      notice(t('Action queued for Inbox', '操作已提交，等待后台处理'));
      await this.refresh(true);
    } catch (error) { logBoundary('task-action', task, 'failed', error); notice(`${t('Action failed', '操作失败')}：${errorText(error)}`); }
  }
}

module.exports = InboxObsidianPlugin;
module.exports.InboxObsidianPlugin = InboxObsidianPlugin;
module.exports.tidyRoots = tidyRoots;
module.exports.vaultFile = vaultFile;
module.exports.shouldHandleLink = shouldHandleLink;
module.exports.NewTaskModal = NewTaskModal;
module.exports.ReceiptView = ReceiptView;
