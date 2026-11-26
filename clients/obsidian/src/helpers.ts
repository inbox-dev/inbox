import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { type App, moment, Notice, type VaultFile } from 'obsidian';
import {
  type AttachmentContext,
  createAttachment,
  localizeError,
  parseLink,
  type TaskAction,
  type TaskLookupStore,
  type TaskRecord,
  type TaskStatus,
  type WorkspaceRef,
} from '../../sdk/src/index.ts';

export const INBOX_ICON_ID = 'inbox-emblem';
export const INBOX_ICON_SVG =
  '<path d="M21 12.5H60.4A4.2 4.2 0 0 1 64.6 16.7V23.3H34.6A7.5 7.5 0 0 0 27.1 30.8V70.8H21A4.2 4.2 0 0 1 16.7 66.7V16.7A4.2 4.2 0 0 1 21 12.5Z" fill="currentColor" fill-opacity="0.32"/><path d="M35.4 27.1H77.1A4.2 4.2 0 0 1 81.3 31.3V70L63.8 87.5H35.4A4.2 4.2 0 0 1 31.3 83.3V31.3A4.2 4.2 0 0 1 35.4 27.1Z" fill="none" stroke="currentColor" stroke-width="6.8" stroke-linejoin="round"/><path d="M63.8 87.5V73.3A3.3 3.3 0 0 1 67.1 70H81.3" fill="none" stroke="currentColor" stroke-width="6.8" stroke-linecap="round" stroke-linejoin="round"/>';
export const TASKS_VIEW = 'inbox-tasks';
export const RECEIPT_VIEW = 'inbox-receipt';
export const PREVIEW_VIEW = 'inbox-preview';

export const GROUPS: ReadonlyArray<readonly [TaskStatus, string, string]> = [
  ['needs-you', 'Needs you', '待处理'],
  ['your-todo', 'Your to-do', '待你操作'],
  ['running', 'Running', '进行中'],
  ['later', 'Later', '暂缓'],
  ['review', 'Review', '完成待看'],
  ['closed', 'Closed', '已归档'],
];

export const TEXT_EXTENSIONS = new Set([
  '.md',
  '.txt',
  '.json',
  '.yaml',
  '.yml',
  '.js',
  '.ts',
  '.py',
  '.go',
  '.html',
  '.css',
  '.log',
  '.sh',
  '.csv',
]);
export const IMAGE_EXTENSIONS = new Set(['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg']);
export const MAX_PREVIEW_BYTES = 2 * 1024 * 1024;
export const MAX_IMAGE_BYTES = 8 * 1024 * 1024;

export const ACTIONS: ReadonlyArray<readonly [TaskAction, string, string]> = [
  ['later', 'Later', '暂缓'],
  ['now', 'Resume', '继续'],
  ['stop', 'Stop', '停止'],
  ['close', 'Close', '关闭'],
  ['restore', 'Restore', '恢复'],
];

export function language(): 'zh' | 'en' {
  const selected = moment?.locale() || globalThis.navigator?.language;
  return /^zh(?:-|$)/i.test(selected || '') ? 'zh' : 'en';
}

export function t(en: string, zh: string): string {
  return language() === 'zh' ? zh : en;
}

export function statusLabel(status: string): string {
  const group = GROUPS.find(([name]) => name === status);
  return group ? t(group[1], group[2]) : status;
}

export function actionsFor(status: TaskStatus): ReadonlyArray<readonly [TaskAction, string, string]> {
  if (status === 'running') return ACTIONS.filter(([name]) => name === 'stop');
  if (status === 'later') return ACTIONS.filter(([name]) => name === 'now');
  if (status === 'closed') return ACTIONS.filter(([name]) => name === 'restore');
  return ACTIONS.filter(([name]) => name === 'later' || name === 'close');
}

export function tidyRoots(value: unknown): string[] {
  return [
    ...new Set(
      (Array.isArray(value) ? value : [])
        .map((v) => String(v || '').trim())
        .filter(Boolean)
        .map((v) =>
          v === '~'
            ? os.homedir()
            : v.startsWith('~/')
              ? path.join(os.homedir(), v.slice(2))
              : path.resolve(v),
        ),
    ),
  ];
}

export function safeTitle(task: { title?: string; id: string }): string {
  return task.title || task.id;
}

export function taskGroup(task: TaskRecord): TaskStatus {
  return task.status === 'needs-you' && task.fault ? 'needs-you' : task.status;
}

export function errorText(error: unknown): string {
  return localizeError(error, language()) || (error instanceof Error ? error.message : String(error));
}

export function notice(message: string): void {
  new Notice(`Inbox: ${message}`);
}

export function logBoundary(
  name: string,
  task: { workspace?: { kind?: string }; id?: string } | null | undefined,
  outcome: string,
  error?: unknown,
): void {
  const fields: Record<string, unknown> = {
    boundary: name,
    workspace: task?.workspace?.kind,
    task: task?.id,
    outcome,
  };
  if (error) {
    fields.reason = errorText(error);
    console.error('Inbox', fields);
  } else {
    console.info('Inbox', fields);
  }
}

export function closestLink(target: EventTarget | null): HTMLAnchorElement | null {
  return (target as HTMLElement | null)?.closest?.('a[href],a[data-href]') ?? null;
}

export function shouldHandleLink(
  link: { classList?: { contains(name: string): boolean } },
  href: string | null | undefined,
  source?: string,
  store?: TaskLookupStore,
): boolean {
  if (!href || href.startsWith('#')) return false;
  if (/^(?:file:\/\/|https?:\/\/|\/)/i.test(href)) return true;
  if (source && store) {
    try {
      return ['file', 'task'].includes(parseLink(href, source, store).kind);
    } catch {
      /* An explicit file reference should show a useful error below. */
    }
  }
  if (href.startsWith('./') || href.startsWith('../') || href.includes('/') || path.extname(href))
    return true;
  return !link.classList?.contains('internal-link');
}

export function canPreview(file: string): boolean {
  try {
    const info = fs.statSync(file);
    return info.isFile() && info.size <= MAX_PREVIEW_BYTES;
  } catch {
    return false;
  }
}

export function insertReplyText(textarea: HTMLTextAreaElement, inserted: string): string {
  const old = textarea.value;
  const start = textarea.selectionStart;
  const end = textarea.selectionEnd;
  textarea.focus();
  textarea.setRangeText(inserted, start, end, 'end');
  textarea.dispatchEvent(new Event('input', { bubbles: true }));
  return old;
}

export function wireAttachments(
  textarea: HTMLTextAreaElement,
  restore: HTMLButtonElement,
  contextFor: () => TaskRecord | WorkspaceRef | undefined,
  stillCurrent: (ctx: TaskRecord | WorkspaceRef) => boolean,
): void {
  restore.style.display = 'none';
  const attach = async (files: File[], longText?: string) => {
    const previous = textarea.value;
    const context = contextFor();
    if (!context) {
      notice(t('Select a workspace', '请选择工作区'));
      return;
    }
    const isTask = 'dir' in context && Boolean(context.dir);
    const logTarget = isTask ? (context as TaskRecord) : { workspace: context as unknown as WorkspaceRef };
    try {
      if (!isTask) {
        throw new Error(
          t(
            'Submit the task before adding attachments to its receipt.',
            '请先提交任务，再在回执中添加附件。',
          ),
        );
      }
      const links: string[] = [];
      if (longText) {
        links.push(
          createAttachment(context as AttachmentContext, Buffer.from(longText, 'utf8'), 'pasted-text.txt')
            .markdown,
        );
      }
      for (const file of files) {
        links.push(
          createAttachment(
            context as AttachmentContext,
            Buffer.from(await file.arrayBuffer()),
            file.name || 'image.png',
          ).markdown,
        );
      }
      if (!textarea.isConnected || !stillCurrent(context)) return;
      insertReplyText(textarea, links.join('\n'));
      restore.style.display = '';
      restore.onclick = () => {
        textarea.value = previous;
        textarea.dispatchEvent(new Event('input', { bubbles: true }));
        restore.style.display = 'none';
      };
      logBoundary('attach', logTarget, 'inserted');
    } catch (error) {
      if (longText && textarea.isConnected && stillCurrent(context)) insertReplyText(textarea, longText);
      logBoundary('attach', logTarget, 'failed', error);
      notice(
        `${t('Attachment was not inserted. Original text kept', '附件未插入，原文保留')}：${errorText(error)}`,
      );
    }
  };
  textarea.addEventListener('paste', (event) => {
    const files = [...(event.clipboardData?.files || [])];
    if (files.length) {
      event.preventDefault();
      void attach(files);
      return;
    }
    const text = event.clipboardData?.getData('text/plain') || '';
    if ([...text].length > 100) {
      event.preventDefault();
      void attach([], text);
    }
  });
  textarea.addEventListener('dragover', (event) => {
    if (event.dataTransfer?.files?.length) event.preventDefault();
  });
  textarea.addEventListener('drop', (event) => {
    const files = [...(event.dataTransfer?.files || [])];
    if (files.length) {
      event.preventDefault();
      void attach(files);
    }
  });
}

export function vaultFile(app: App, absolute: string): VaultFile | null {
  const adapter = app.vault.adapter;
  const root = typeof adapter.getBasePath === 'function' ? adapter.getBasePath() : undefined;
  if (!root) return null;
  const relative = path.relative(root, absolute);
  if (!relative || relative === '..' || relative.startsWith(`..${path.sep}`) || path.isAbsolute(relative)) {
    return null;
  }
  const file = app.vault.getAbstractFileByPath(relative.split(path.sep).join('/'));
  return file?.extension ? file : null;
}

export function renderLocalImages(container: HTMLElement, source: string, store: TaskLookupStore): void {
  for (const image of container.querySelectorAll('img[src]')) {
    const raw = image.getAttribute('src');
    if (!raw || raw.startsWith('data:') || raw.startsWith('app:')) continue;
    try {
      const resolved = parseLink(raw, source, store);
      if (resolved.kind !== 'file') continue;
      const file = resolved.target;
      const ext = path.extname(file).toLowerCase();
      if (!IMAGE_EXTENSIONS.has(ext) || ext === '.svg') continue;
      if (fs.statSync(file).size > MAX_IMAGE_BYTES) continue;
      const mime =
        ext === '.jpg' || ext === '.jpeg'
          ? 'image/jpeg'
          : ext === '.gif'
            ? 'image/gif'
            : ext === '.webp'
              ? 'image/webp'
              : 'image/png';
      image.setAttribute('src', `data:${mime};base64,${fs.readFileSync(file).toString('base64')}`);
    } catch {
      /* Keep the original link visible if a local image has moved. */
    }
  }
}
