import fs from 'node:fs';
import path from 'node:path';
import { inside, real } from './files.ts';
import type { TaskAction, TaskRecord, TaskStatus } from './types.ts';

export type ReceiptLinkGroup = 'artifact' | 'task' | 'other' | 'log';

export interface ReceiptLinkItem {
  label: string;
  href: string;
  group: ReceiptLinkGroup;
  earlier?: boolean;
}

const GROUP_RANK: Record<ReceiptLinkGroup, number> = {
  artifact: 0,
  task: 1,
  other: 2,
  log: 3,
};

const PENDING_RANK: Record<string, number> = {
  'needs-you': 0,
  'your-todo': 1,
  review: 2,
};

const SWITCH_RANK: Record<string, number> = {
  'needs-you': 0,
  'your-todo': 1,
  review: 2,
  running: 3,
  later: 4,
};

const STATUS_BUCKET: Record<string, string> = {
  'needs-you': 'action',
  'your-todo': 'action',
  review: 'done',
  running: 'doing',
  later: 'later',
  closed: 'archive',
};

export interface TaskSwitchItem {
  kind: 'task' | 'new';
  task?: TaskRecord;
  bucket: string;
  label: string;
  current?: boolean;
}

const SKIP_TOP_DIRS = new Set(['projects', 'settings', 'attach', 'library', 'node_modules']);
const MD_LINK_RE = /(!?)\[([^\]]+)\]\((<[^>\n]+>|[^)\s]+)(?:\s+"[^"]*")?\)/g;

export function statusBucket(status: string): string {
  return STATUS_BUCKET[status] ?? status;
}

export function availableTaskActions(status: TaskStatus): TaskAction[] {
  if (status === 'running') return ['stop'];
  if (status === 'later') return ['now', 'idea', 'pin', 'close'];
  if (status === 'closed') return ['restore'];
  return ['close', 'later', 'idea', 'pin'];
}

export function extractTaskIdFromPath(filePath: string, workspaceRoot?: string): string | undefined {
  if (!filePath) return undefined;
  const normalized = filePath.split(path.sep).join('/');
  if (workspaceRoot) {
    const root = real(workspaceRoot) || path.resolve(workspaceRoot);
    const target = real(filePath) || path.resolve(filePath);
    if (!inside(target, root)) return undefined;
  }
  const match = /\/\.inbox\/tasks\/([a-z0-9]+(?:-[a-z0-9]+)*)(?:\/|$)/i.exec(normalized);
  return match?.[1];
}

export function extractReceiptLinks(markdown: string): ReceiptLinkItem[] {
  const normalized = markdown.replace(/\r\n/g, '\n');
  let body = normalized;
  if (normalized.startsWith('---\n')) {
    const end = normalized.indexOf('\n---\n', 4);
    if (end >= 0) {
      body = normalized.slice(end + 5);
    }
  }

  const items: ReceiptLinkItem[] = [];
  const seen = new Set<string>();
  let section: 'summary' | 'artifact' | 'session' | 'other' = 'summary';
  let inFence = false;
  let detailsDepth = 0;

  for (const line of body.split('\n')) {
    const trimmed = line.trim();
    if (trimmed.startsWith('```') || trimmed.startsWith('~~~')) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;

    if (trimmed.startsWith('## ')) {
      const heading = trimmed.slice(3).trim().toLowerCase();
      if (heading === 'reply' || heading === 'your reply' || heading === '回复' || heading === '你的答复') {
        break;
      }
      detailsDepth = 0;
      if (heading === 'artifacts' || heading === '产物') {
        section = 'artifact';
      } else if (heading === 'session' || heading === '会话') {
        section = 'session';
      } else {
        section = 'other';
      }
      continue;
    }

    if (/<details\b/i.test(trimmed)) detailsDepth++;
    if (/<\/details>/i.test(trimmed)) detailsDepth = Math.max(0, detailsDepth - 1);

    MD_LINK_RE.lastIndex = 0;
    for (let match = MD_LINK_RE.exec(line); match; match = MD_LINK_RE.exec(line)) {
      if (match[1] === '!') continue;
      const label = (match[2] ?? '').trim();
      const href = (match[3] ?? '').trim().replace(/^<|>$/g, '');
      if (!label || !href || href.startsWith('#') || seen.has(href)) continue;
      seen.add(href);
      const group = classifyLink(href, section);
      const earlier = detailsDepth > 0;
      items.push(earlier ? { label, href, group, earlier } : { label, href, group });
    }
  }

  return items.sort((a, b) => {
    const groupDiff = GROUP_RANK[a.group] - GROUP_RANK[b.group];
    if (groupDiff !== 0) return groupDiff;
    const earlierDiff = (a.earlier ? 1 : 0) - (b.earlier ? 1 : 0);
    return earlierDiff;
  });
}

function classifyLink(href: string, section: 'summary' | 'artifact' | 'session' | 'other'): ReceiptLinkGroup {
  if (section === 'artifact') return 'artifact';
  if (/\/\.inbox\/tasks\/[^/]+\/\.run\/(?:progress\.log|chat\.md)$/i.test(href)) return 'log';
  if (/\/\.inbox\/tasks\/[^/]+\/receipt\.md$/i.test(href)) return 'task';
  return 'other';
}

export function pickNextPendingTask(tasks: TaskRecord[], currentTaskId?: string): TaskRecord | null {
  const pending = tasks
    .filter((t) => Object.hasOwn(PENDING_RANK, t.status))
    .sort((a, b) => {
      const rankDiff = (PENDING_RANK[a.status] ?? 99) - (PENDING_RANK[b.status] ?? 99);
      if (rankDiff !== 0) return rankDiff;
      if (b.updated !== a.updated) return b.updated - a.updated;
      return a.id.localeCompare(b.id);
    });
  if (pending.length === 0) return null;
  if (!currentTaskId) return pending[0] ?? null;
  const idx = pending.findIndex((t) => t.id === currentTaskId);
  if (idx < 0) return pending[0] ?? null;
  return pending[(idx + 1) % pending.length] ?? null;
}

export function listSwitchableTasks(
  tasks: TaskRecord[],
  currentTaskId?: string,
  includeNew = true,
): TaskSwitchItem[] {
  const active = tasks
    .filter((t) => t.status !== 'closed')
    .sort((a, b) => {
      const aCur = a.id === currentTaskId ? 1 : 0;
      const bCur = b.id === currentTaskId ? 1 : 0;
      if (aCur !== bCur) return aCur - bCur;
      const rankDiff = (SWITCH_RANK[a.status] ?? 9) - (SWITCH_RANK[b.status] ?? 9);
      if (rankDiff !== 0) return rankDiff;
      if (b.updated !== a.updated) return b.updated - a.updated;
      return a.id.localeCompare(b.id);
    });

  const items: TaskSwitchItem[] = active.map((task) => {
    const bucket = statusBucket(task.status);
    const isCurrent = task.id === currentTaskId;
    const title = task.title?.trim();
    const name = title && title !== task.id ? `${title} (${task.id})` : task.id;
    const proj = task.project ? ` · ${task.project}` : '';
    const suffix = isCurrent ? ' (current)' : '';
    return {
      kind: 'task',
      task,
      bucket,
      label: `[${bucket}] ${name}${proj}${suffix}`,
      current: isCurrent,
    };
  });

  if (includeNew) {
    items.push({
      kind: 'new',
      bucket: 'new',
      label: '[new] New Inbox task (new.md)',
    });
  }
  return items;
}

export function findVisibleTaskPath(task: TaskRecord): string {
  const wsRoot = path.resolve(task.workspace.root);
  let receiptStat: fs.Stats | null = null;
  try {
    receiptStat = fs.statSync(task.receipt);
  } catch {
    receiptStat = null;
  }
  const receiptReal = real(task.receipt) || path.resolve(task.receipt);

  let dirs: fs.Dirent[];
  try {
    dirs = fs.readdirSync(wsRoot, { withFileTypes: true });
  } catch {
    return '';
  }

  for (const dir of dirs) {
    if (!dir.isDirectory() || dir.name.startsWith('.') || SKIP_TOP_DIRS.has(dir.name)) continue;
    const dirAbs = path.join(wsRoot, dir.name);
    const direct = path.join(dirAbs, `${task.id}.md`);
    if (fs.existsSync(direct)) {
      return direct;
    }
    if (!receiptStat) continue;
    let entries: fs.Dirent[];
    try {
      entries = fs.readdirSync(dirAbs, { withFileTypes: true });
    } catch {
      continue;
    }
    for (const entry of entries) {
      if (!entry.name.endsWith('.md')) continue;
      const candidate = path.join(dirAbs, entry.name);
      try {
        const st = fs.statSync(candidate);
        if ((st.ino === receiptStat.ino && st.dev === receiptStat.dev) || real(candidate) === receiptReal) {
          return candidate;
        }
      } catch {
        // ignore broken links
      }
    }
  }
  return '';
}

export function findVisibleTaskRelPath(task: TaskRecord, baseRoot: string): string {
  const found = findVisibleTaskPath(task);
  if (!found) return '';
  const base = path.resolve(baseRoot);
  const rel = path.relative(base, found).split(path.sep).join('/');
  return rel && !rel.startsWith('..') ? rel : '';
}
