import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { shell } from 'electron';
import { addIcon, Plugin, type WorkspaceLeaf } from 'obsidian';
import {
  discoverWorkspaces,
  parseLink,
  performAction,
  submitReply,
  type TaskAction,
  type TaskRecord,
  TaskStore,
  type WorkspaceRef,
} from '../../sdk/src/index.ts';
import {
  errorText,
  INBOX_ICON_ID,
  INBOX_ICON_SVG,
  logBoundary,
  notice,
  PREVIEW_VIEW,
  RECEIPT_VIEW,
  shouldHandleLink,
  TASKS_VIEW,
  t,
  tidyRoots,
  vaultFile,
} from './helpers.ts';
import { InboxSettings, NewTaskModal } from './modal.ts';
import { type ObsidianPluginHost, PreviewView, ReceiptView, TasksView } from './views.ts';

export class InboxObsidianPlugin extends Plugin implements ObsidianPluginHost {
  settings: { workspaceRoots: string[]; drafts: Record<string, string> } = { workspaceRoots: [], drafts: {} };
  saveQueue: Promise<void> = Promise.resolve();
  draftTimer: ReturnType<typeof setTimeout> | null = null;
  activeRequest = 0;
  intentLeaf: WorkspaceLeaf | null = null;
  internalNavigationDepth = 0;
  intentFile: string | null = null;
  previewLeaf?: WorkspaceLeaf;
  store!: TaskStore;

  workspaceRoots(): string[] {
    const vault = this.app.vault.adapter.getBasePath?.();
    return [...this.settings.workspaceRoots, ...(vault ? [vault] : []), path.join(os.homedir(), 'inbox')];
  }

  async onload(): Promise<void> {
    const saved = (await this.loadData()) as {
      workspaceRoots?: unknown;
      drafts?: Record<string, string>;
    } | null;
    this.settings = { workspaceRoots: tidyRoots(saved?.workspaceRoots), drafts: saved?.drafts || {} };
    this.saveQueue = Promise.resolve();
    this.draftTimer = null;
    this.activeRequest = 0;
    this.intentLeaf = null;
    this.internalNavigationDepth = 0;
    this.intentFile = null;
    this.store = new TaskStore(discoverWorkspaces(this.workspaceRoots()));
    this.store.refresh();
    if (typeof addIcon === 'function') addIcon(INBOX_ICON_ID, INBOX_ICON_SVG);
    this.registerView(TASKS_VIEW, (leaf) => new TasksView(leaf, this));
    this.registerView(RECEIPT_VIEW, (leaf) => new ReceiptView(leaf, this));
    this.registerView(PREVIEW_VIEW, (leaf) => new PreviewView(leaf, this));
    this.addSettingTab(new InboxSettings(this.app, this));
    this.addRibbonIcon(INBOX_ICON_ID, t('Open Inbox tasks', '打开 Inbox 任务'), () => void this.showTasks());
    this.addCommand({
      id: 'open-tasks',
      name: t('Open task list', '打开任务列表'),
      callback: () => void this.showTasks(),
    });
    this.addCommand({
      id: 'new-task',
      name: t('New task', '新建任务'),
      callback: () => new NewTaskModal(this.app, this).open(),
    });
    this.addCommand({
      id: 'back-task',
      name: t('Previous task', '返回上一任务'),
      callback: () => {
        const view = this.app.workspace.activeLeaf?.view;
        if (view instanceof ReceiptView) void view.goBack();
      },
    });
    this.registerEvent(
      this.app.workspace.on('active-leaf-change', (leaf: WorkspaceLeaf | null) =>
        this.cancelOnLeafChange(leaf),
      ),
    );
    this.registerEvent(
      this.app.workspace.on('file-open', (file: { path?: string } | null) => {
        if (this.internalNavigationDepth || !this.intentLeaf) return;
        if (file?.path && file.path === this.intentFile) return;
        this.activeRequest++;
        this.intentLeaf = null;
      }),
    );
    this.registerInterval(window.setInterval(() => void this.refresh(false), 3000));
    logBoundary('activate', null, 'ready');
  }

  async onunload(): Promise<void> {
    if (this.draftTimer) clearTimeout(this.draftTimer);
    await this.persist();
  }

  cancelOnLeafChange(leaf: WorkspaceLeaf | null): void {
    if (this.internalNavigationDepth || leaf === this.intentLeaf) return;
    this.activeRequest++;
    this.intentLeaf = null;
  }

  internalNavigate<T>(callback: () => T): T {
    this.internalNavigationDepth++;
    try {
      return callback();
    } finally {
      this.internalNavigationDepth--;
    }
  }

  finishNavigation(request: number): void {
    if (request === this.activeRequest) {
      this.intentLeaf = null;
      this.intentFile = null;
    }
  }

  persist(): Promise<void> {
    this.saveQueue = this.saveQueue.catch(() => {}).then(() => this.saveData(this.settings));
    return this.saveQueue;
  }

  setDraft(key: string, text: string): void {
    if (text) this.settings.drafts[key] = text;
    else delete this.settings.drafts[key];
    if (this.draftTimer) clearTimeout(this.draftTimer);
    this.draftTimer = setTimeout(() => {
      this.draftTimer = null;
      void this.persist();
    }, 250);
  }

  async refresh(showError: boolean): Promise<void> {
    try {
      const roots = discoverWorkspaces(this.workspaceRoots());
      const signature = (list: WorkspaceRef[]) => list.map((w) => `${w.kind}:${w.root}`).join('|');
      if (signature(this.store.workspaces) !== signature(roots)) this.store = new TaskStore(roots);
      const before = this.store.tasks.map((task) => `${task.key}:${task.status}:${task.updated}`).join('|');
      this.store.refresh();
      const after = this.store.tasks.map((task) => `${task.key}:${task.status}:${task.updated}`).join('|');
      if (showError || before !== after) {
        for (const leaf of this.app.workspace.getLeavesOfType(TASKS_VIEW)) leaf.view.render();
        for (const leaf of this.app.workspace.getLeavesOfType(RECEIPT_VIEW)) await leaf.view.refreshContent();
        logBoundary('refresh', null, 'changed');
      }
      for (const leaf of this.app.workspace.getLeavesOfType(PREVIEW_VIEW)) await leaf.view.refreshProgress();
    } catch (error) {
      logBoundary('refresh', null, 'failed', error);
      if (showError) notice(`${t('Refresh failed', '刷新失败')}：${errorText(error)}`);
    }
  }

  async showTasks(): Promise<void> {
    const leaf = this.app.workspace.getLeavesOfType(TASKS_VIEW)[0] || this.app.workspace.getLeftLeaf(false);
    if (!leaf) {
      notice(t('Could not open task panel', '无法创建任务面板'));
      return;
    }
    await leaf.setViewState({ type: TASKS_VIEW, active: true });
    this.app.workspace.revealLeaf(leaf);
  }

  async openTask(
    original: TaskRecord,
    { rememberHistory = true }: { rememberHistory?: boolean } = {},
  ): Promise<boolean> {
    const request = ++this.activeRequest;
    const task = this.store.getTask(original.key) || original;
    this.intentLeaf = null;
    this.intentFile = null;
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
    } catch (error) {
      logBoundary('open-task', task, 'failed', error);
      notice(`${t('Could not open receipt', '打开回执失败')}：${errorText(error)}`);
      return false;
    } finally {
      this.finishNavigation(request);
    }
  }

  async showProgress(task: TaskRecord): Promise<void> {
    if (!task.progress || !fs.existsSync(task.progress)) {
      notice(t('This task has no progress log yet', '这条任务还没有进度记录'));
      return;
    }
    await this.openFile(task.progress, undefined, this.app.workspace.activeLeaf ?? undefined);
  }

  async openTarget(href: string, source: string, sourceLeaf: WorkspaceLeaf): Promise<void> {
    const request = ++this.activeRequest;
    let target: ReturnType<typeof parseLink>;
    try {
      target = parseLink(href, source, this.store);
    } catch (error) {
      logBoundary('open-target', this.store.getTask(source), 'failed', error);
      notice(`${t('Could not open link', '链接无法打开')}：${errorText(error)}`);
      return;
    }
    if (!target) {
      notice(t('Could not open link', '链接无法打开'));
      return;
    }
    if (target.kind === 'web') {
      await shell.openExternal(target.target);
      return;
    }
    if (request !== this.activeRequest || this.app.workspace.activeLeaf !== sourceLeaf) return;
    if (target.kind === 'task') {
      const found = target.task || this.store.getTask(target.target);
      if (found) await this.openTask(found);
      return;
    }
    await this.openFile(target.target, target.line, sourceLeaf, request);
  }

  async openFile(
    file: string,
    line?: number,
    sourceLeaf?: WorkspaceLeaf,
    request = ++this.activeRequest,
  ): Promise<void> {
    try {
      if (!file || !fs.existsSync(file)) {
        notice(t('Target file was not found', '找不到目标文件'));
        return;
      }
      if (request !== this.activeRequest || (sourceLeaf && this.app.workspace.activeLeaf !== sourceLeaf))
        return;
      const existing = this.previewLeaf?.parent
        ? this.previewLeaf
        : this.app.workspace.getLeavesOfType(PREVIEW_VIEW)[0];
      const leaf = existing || this.internalNavigate(() => this.app.workspace.getLeaf('split', 'vertical'));
      this.previewLeaf = leaf;
      this.intentLeaf = leaf;
      if (request !== this.activeRequest) return;
      const native = vaultFile(this.app, file);
      this.intentFile = native?.path || null;
      if (native) {
        await leaf.openFile(native, {
          active: false,
          ...(line ? { eState: { line: Math.max(0, line - 1) } } : {}),
        });
      } else {
        await leaf.setViewState({ type: PREVIEW_VIEW, active: false });
        if (request !== this.activeRequest) return;
        await leaf.view.show(file, line);
      }
      if (request !== this.activeRequest) return;
      if (sourceLeaf && this.app.workspace.activeLeaf === leaf) {
        this.internalNavigate(() => this.app.workspace.setActiveLeaf(sourceLeaf, { focus: true }));
      }
      logBoundary('open-file', this.store.getTask(sourceLeaf?.view?.taskKey), 'done');
    } finally {
      this.finishNavigation(request);
    }
  }

  async submit(
    task: TaskRecord,
    version: string,
    textarea: HTMLTextAreaElement,
    button: HTMLButtonElement,
    view: ReceiptView,
  ): Promise<void> {
    if (view.sending) return;
    const text = textarea.value.trim();
    if (!text) {
      notice(t('Write a reply first', '请先写答复'));
      return;
    }
    view.sending = true;
    button.disabled = true;
    logBoundary('submit-reply', task, 'start');
    try {
      this.store.refresh();
      const current = this.store.getTask(task.key);
      if (!current)
        throw new Error(t('Task moved. Refresh the list and retry.', '任务已移走，请刷新列表后重试'));
      const result = submitReply(current, text, { expectedVersion: version });
      this.setDraft(task.key, '');
      await this.persist();
      textarea.value = '';
      logBoundary('submit-reply', task, result.state || 'queued');
      notice(t('Reply queued for Inbox', '答复已提交，等待后台处理'));
    } catch (error) {
      logBoundary('submit-reply', task, 'failed', error);
      notice(`${t('Reply kept. Review and retry', '答复仍保留，请检查后重试')}：${errorText(error)}`);
    } finally {
      view.sending = false;
      button.disabled = false;
    }
  }

  async action(task: TaskRecord, action: TaskAction): Promise<void> {
    try {
      this.store.refresh();
      const current = this.store.getTask(task.key);
      if (!current)
        throw new Error(t('Task moved. Refresh the list and retry.', '任务已移走，请刷新列表后重试'));
      const result = performAction(current, action);
      logBoundary('task-action', task, result.state || 'submitted');
      notice(t('Action queued for Inbox', '操作已提交，等待后台处理'));
      await this.refresh(true);
    } catch (error) {
      logBoundary('task-action', task, 'failed', error);
      notice(`${t('Action failed', '操作失败')}：${errorText(error)}`);
    }
  }
}

export default InboxObsidianPlugin;
export { NewTaskModal, ReceiptView, shouldHandleLink, tidyRoots, vaultFile };
