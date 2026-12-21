import { Notice, Plugin, type VaultFile, type WorkspaceLeaf } from 'obsidian';
import {
  buildObsidianExplorerCss,
  DEFAULT_EXPLORER_SORT_ORDER,
  DEFAULT_HIDDEN_ENTRIES,
} from '../../sdk/src/obsidian-css.ts';
import { registerHtmlPreview } from './html-view.ts';

export const MOBILE_STYLE_ID = 'inbox-workspace-visibility';
export const MOBILE_BAR_CLASS = 'inbox-mobile-bar';

export type MobileFileRole = 'new' | 'action' | 'doing' | 'done' | 'later' | 'none';
export type MobileActionKind = 'send' | 'close' | 'later' | 'now';

const CHECKBOX_LINE_RE = /^\s*-\s*\[([ xX])\]\s*(send|close|later)\b.*$/;
const ACK_LINE_RE = /^>\s*✓[^\n]*\n?/gm;
const COMMENT_RE = /<!--[\s\S]*?-->/g;
const REPLY_HEADING_RE = /^(##\s+(?:Reply|Your Reply|Your reply|回复|你的答复))[ \t]*$/;

export function classifyRemotePath(relPath?: string): MobileFileRole {
  const norm = (relPath ?? '').replace(/\\/g, '/').replace(/^\/+/, '');
  if (!norm.endsWith('.md')) return 'none';
  if (norm === 'new.md' || norm === 'compose.md') return 'new';
  if (/^(?:0-)?action\/[^/]+\.md$/.test(norm)) return 'action';
  if (/^(?:1-)?doing\/[^/]+\.md$/.test(norm)) return 'doing';
  if (/^(?:2-)?done\/[^/]+\.md$/.test(norm)) return 'done';
  if (/^(?:3-)?later\/[^/]+\.md$/.test(norm)) return 'later';
  return 'none';
}

export function detectChineseUI(content: string): boolean {
  if (/^##\s+(?:回复|你的答复|摘要|结论)/m.test(content)) return true;
  if (typeof navigator !== 'undefined' && /^zh\b/i.test(navigator.language ?? '')) return true;
  return false;
}

function splitFrontmatter(text: string): { frontmatter: string; body: string } {
  const norm = text.replace(/\r\n/g, '\n');
  if (!norm.startsWith('---\n')) return { frontmatter: '', body: norm };
  const end = norm.indexOf('\n---\n', 4);
  if (end < 0) return { frontmatter: '', body: norm };
  return { frontmatter: norm.slice(0, end + 5), body: norm.slice(end + 5) };
}

function splitReplySection(text: string): { head: string; heading: string; answer: string } | null {
  const lines = text.replace(/\r\n/g, '\n').split('\n');
  let fenced = false;
  for (let i = 0; i < lines.length; i += 1) {
    const trimmed = (lines[i] ?? '').trim();
    if (trimmed.startsWith('```') || trimmed.startsWith('~~~')) {
      fenced = !fenced;
      continue;
    }
    if (!fenced && REPLY_HEADING_RE.test(trimmed)) {
      return {
        head: lines.slice(0, i).join('\n').replace(/\n+$/, ''),
        heading: trimmed,
        answer: lines.slice(i + 1).join('\n'),
      };
    }
  }
  return null;
}

function stripNonContent(body: string): string {
  const cleaned = body.replace(COMMENT_RE, '').replace(ACK_LINE_RE, '');
  return cleaned
    .split('\n')
    .filter((line) => !CHECKBOX_LINE_RE.test(line))
    .join('\n')
    .trim();
}

export interface ActionResult {
  ok: boolean;
  nextContent?: string;
  emptyReason?: boolean;
}

/**
 * Apply a one-tap mobile action to a pure-Markdown remote file (`new.md` or receipt).
 * Always writes standard `- [x] send|close|later` checkboxes so desktop & pure-file mode stay 100% compatible.
 */
export function applyMobileAction(raw: string, role: MobileFileRole, action: MobileActionKind): ActionResult {
  const norm = raw.replace(/\r\n/g, '\n');
  if (role === 'new') {
    const { frontmatter, body } = splitFrontmatter(norm);
    const userText = stripNonContent(body);
    if (!userText) return { ok: false, emptyReason: true };
    const nextBody = `\n- [x] send\n\n${userText}\n`;
    return { ok: true, nextContent: `${frontmatter}${nextBody}` };
  }
  const split = splitReplySection(norm);
  if (!split) return { ok: false };
  const userReply = stripNonContent(split.answer);
  if (action === 'send' && !userReply) {
    return { ok: false, emptyReason: true };
  }
  if (action === 'close') {
    return {
      ok: true,
      nextContent: `${split.head}\n\n${split.heading}\n\n- [ ] send\n- [x] close\n- [ ] later\n`,
    };
  }
  if (action === 'later') {
    return {
      ok: true,
      nextContent: `${split.head}\n\n${split.heading}\n\n- [ ] send\n- [ ] close\n- [x] later\n`,
    };
  }
  const replyText = action === 'now' ? 'now' : userReply;
  return {
    ok: true,
    nextContent: `${split.head}\n\n${split.heading}\n\n- [x] send\n- [ ] close\n- [ ] later\n\n${replyText}\n`,
  };
}

export function clearNewDraft(raw: string): string {
  const { frontmatter } = splitFrontmatter(raw.replace(/\r\n/g, '\n'));
  return `${frontmatter}\n- [ ] send\n`;
}

function labels(isZH: boolean) {
  return isZH
    ? {
        send: '发送',
        close: '关单',
        later: '暂缓',
        now: '恢复',
        clear: '清空',
        jump: '↓ 回复',
        emptyNew: '请先输入任务内容',
        emptyReply: '请先在 ## 回复 下输入内容',
        sentNew: '✓ 新任务已提交，等待同步…',
        sentReply: '✓ 回复已提交，等待同步…',
        sentClose: '✓ 已提交关单，等待同步…',
        sentLater: '✓ 已提交暂缓，等待同步…',
        sentNow: '✓ 已提交恢复，等待同步…',
        cleared: '已清空草稿',
      }
    : {
        send: 'Send',
        close: 'Close',
        later: 'Later',
        now: 'Resume',
        clear: 'Clear',
        jump: '↓ Reply',
        emptyNew: 'Write a task request first',
        emptyReply: 'Write a reply under ## Reply first',
        sentNew: '✓ Task submitted, syncing…',
        sentReply: '✓ Reply submitted, syncing…',
        sentClose: '✓ Close submitted, syncing…',
        sentLater: '✓ Deferred to later, syncing…',
        sentNow: '✓ Resume submitted, syncing…',
        cleared: 'Draft cleared',
      };
}

export class InboxMobilePlugin extends Plugin {
  private styleEl?: HTMLStyleElement;
  private mountedBars = new Set<HTMLElement>();

  onload(): void {
    this.installExplorerCss();
    registerHtmlPreview(this);
    this.registerCommands();
    this.registerEvent(
      this.app.workspace.on('active-leaf-change', () => {
        this.refreshActionBar();
      }),
    );
    this.registerEvent(
      this.app.workspace.on('file-open', () => {
        this.refreshActionBar();
      }),
    );
    this.refreshActionBar();
  }

  override onunload(): void {
    this.clearBars();
    if (this.styleEl) {
      this.styleEl.remove();
      this.styleEl = undefined;
    }
  }

  private installExplorerCss(): void {
    if (typeof document === 'undefined' || !document.head) return;
    const css = buildObsidianExplorerCss(DEFAULT_HIDDEN_ENTRIES, DEFAULT_EXPLORER_SORT_ORDER);
    let el = document.getElementById(MOBILE_STYLE_ID) as HTMLStyleElement | null;
    if (!el) {
      el = document.createElement('style');
      el.id = MOBILE_STYLE_ID;
      document.head.appendChild(el);
    }
    el.textContent = css;
    this.styleEl = el;
  }

  private registerCommands(): void {
    this.addCommand?.({
      id: 'inbox-mobile-send',
      name: 'Inbox: Send current task or reply',
      callback: () => {
        void this.triggerActiveAction('send');
      },
    });
    this.addCommand?.({
      id: 'inbox-mobile-close',
      name: 'Inbox: Close current task',
      callback: () => {
        void this.triggerActiveAction('close');
      },
    });
    this.addCommand?.({
      id: 'inbox-mobile-later',
      name: 'Inbox: Defer current task (later)',
      callback: () => {
        void this.triggerActiveAction('later');
      },
    });
    this.addCommand?.({
      id: 'inbox-mobile-open-new',
      name: 'Inbox: Open new.md',
      callback: () => {
        const file = this.app.vault.getAbstractFileByPath('new.md');
        const leaf = this.activeLeaf();
        if (file && leaf) void leaf.openFile(file);
      },
    });
  }

  private activeLeaf(): WorkspaceLeaf | null {
    return (
      this.app.workspace.getMostRecentLeaf?.() ?? this.app.workspace.getLeavesOfType('markdown')[0] ?? null
    );
  }

  private activeFile(leaf: WorkspaceLeaf | null): VaultFile | null {
    return (leaf?.view?.file as VaultFile | undefined) ?? null;
  }

  private clearBars(): void {
    for (const bar of this.mountedBars) {
      bar.remove();
    }
    this.mountedBars.clear();
  }

  private refreshActionBar(): void {
    try {
      this.clearBars();
      if (typeof document === 'undefined') return;
      const leaf = this.activeLeaf();
      const file = this.activeFile(leaf);
      const role = classifyRemotePath(file?.path);
      if (role === 'none' || !leaf?.view?.containerEl) return;

      const container = leaf.view.containerEl as HTMLElement;
      const raw = this.readEditorOrCached(leaf);
      const text = labels(detectChineseUI(raw));
      const bar = document.createElement('div');
      bar.className = MOBILE_BAR_CLASS;

      const addBtn = (label: string, cls: string, onClick: () => void) => {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = `inbox-mobile-btn ${cls}`;
        btn.textContent = label;
        btn.addEventListener('click', (evt) => {
          evt.preventDefault();
          onClick();
        });
        bar.appendChild(btn);
      };

      if (role === 'new') {
        addBtn(text.send, 'mod-primary', () => void this.triggerActiveAction('send'));
        addBtn(text.clear, 'mod-muted', () => void this.clearActiveNew());
      } else {
        addBtn(text.jump, 'mod-muted', () => this.scrollToReply(leaf));
        addBtn(text.send, 'mod-primary', () => void this.triggerActiveAction('send'));
        addBtn(text.close, 'mod-success', () => void this.triggerActiveAction('close'));
        if (role === 'later') {
          addBtn(text.now, 'mod-muted', () => void this.triggerActiveAction('now'));
        } else {
          addBtn(text.later, 'mod-muted', () => void this.triggerActiveAction('later'));
        }
      }

      container.appendChild(bar);
      this.mountedBars.add(bar);
    } catch {
      // Never crash mobile leaf transitions (e.g. non-markdown HTML/PDF views).
    }
  }

  private readEditorOrCached(leaf: WorkspaceLeaf): string {
    const editorVal = leaf.view?.editor?.getValue?.();
    if (typeof editorVal === 'string') return editorVal;
    return typeof leaf.view?.data === 'string' ? leaf.view.data : '';
  }

  private scrollToReply(leaf: WorkspaceLeaf): void {
    const editor = leaf.view?.editor;
    if (editor?.lastLine && editor.setCursor) {
      const last = editor.lastLine();
      editor.setCursor({ line: last, ch: 0 });
      editor.scrollIntoView?.({ from: { line: last, ch: 0 }, to: { line: last, ch: 0 } }, true);
      editor.focus?.();
      return;
    }
    const contentEl = leaf.view?.contentEl as HTMLElement | undefined;
    if (contentEl) {
      contentEl.scrollTop = contentEl.scrollHeight;
    }
  }

  private async readContent(leaf: WorkspaceLeaf, file: VaultFile): Promise<string> {
    const editorVal = leaf.view?.editor?.getValue?.();
    if (typeof editorVal === 'string') return editorVal;
    if (this.app.vault.read) return this.app.vault.read(file);
    if (this.app.vault.cachedRead) return this.app.vault.cachedRead(file);
    return '';
  }

  private async writeContent(leaf: WorkspaceLeaf, file: VaultFile, next: string): Promise<void> {
    if (this.app.vault.modify) {
      await this.app.vault.modify(file, next);
      return;
    }
    leaf.view?.editor?.setValue?.(next);
  }

  private async clearActiveNew(): Promise<void> {
    const leaf = this.activeLeaf();
    const file = this.activeFile(leaf);
    if (!leaf || !file || classifyRemotePath(file.path) !== 'new') return;
    const raw = await this.readContent(leaf, file);
    const text = labels(detectChineseUI(raw));
    await this.writeContent(leaf, file, clearNewDraft(raw));
    new Notice(text.cleared);
  }

  async triggerActiveAction(action: MobileActionKind): Promise<boolean> {
    const leaf = this.activeLeaf();
    const file = this.activeFile(leaf);
    if (!leaf || !file) return false;
    const role = classifyRemotePath(file.path);
    if (role === 'none') return false;
    const raw = await this.readContent(leaf, file);
    const text = labels(detectChineseUI(raw));
    const result = applyMobileAction(raw, role, action);
    if (!result.ok || !result.nextContent) {
      if (result.emptyReason) {
        if (role !== 'new') this.scrollToReply(leaf);
        new Notice(role === 'new' ? text.emptyNew : text.emptyReply);
      }
      return false;
    }
    await this.writeContent(leaf, file, result.nextContent);
    const toast =
      role === 'new'
        ? text.sentNew
        : action === 'close'
          ? text.sentClose
          : action === 'later'
            ? text.sentLater
            : action === 'now'
              ? text.sentNow
              : text.sentReply;
    new Notice(toast);
    return true;
  }
}

export default InboxMobilePlugin;
