import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { atomicWrite, digest, entries, inside, json, real, splitAnswer } from './files.ts';
import { CoreError, STATUSES } from './messages.ts';
import type {
  AttachmentResult,
  NewTaskAttachment,
  ParsedLink,
  ProjectGroup,
  QueueReplyResult,
  ReceiptSnapshot,
  SubmitNewResult,
  TaskAction,
  TaskRecord,
  TaskStatus,
  WorkspaceRef,
} from './types.ts';

export const PROTOCOL_VERSION = 1;
export const DEFAULT_PROJECT = '_general';
const taskID = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
const projectNamePattern = /^[a-zA-Z0-9_-]{1,80}$/;
const VALID_ACTIONS: readonly string[] = ['close', 'idea', 'keep', 'later', 'now', 'pin', 'restore', 'stop'];
const absent = (error: unknown): boolean => {
  const code = (error as NodeJS.ErrnoException | undefined)?.code;
  return code === 'ENOENT' || code === 'ENOTDIR';
};

function stat(file: string): fs.Stats | undefined {
  try {
    return fs.lstatSync(file);
  } catch (error) {
    if (!absent(error)) throw error;
    return undefined;
  }
}

export type RootInput = string | { root?: string } | null | undefined;

export function discoverWorkspaces(roots: readonly RootInput[] = [], home = os.homedir()): WorkspaceRef[] {
  const found = new Map<string, WorkspaceRef>();
  for (const input of [...(roots || []), path.join(home, 'inbox')]) {
    const supplied = typeof input === 'string' ? input : input?.root;
    if (!supplied) continue;
    const expanded =
      supplied === '~'
        ? home
        : /^~[/\\]/.test(supplied)
          ? path.resolve(home, supplied.slice(2))
          : path.resolve(supplied);
    const root = real(expanded);
    if (!root || found.has(root) || !stat(root)?.isDirectory()) continue;
    if (
      stat(path.join(root, '.inbox', 'tasks'))?.isDirectory() ||
      stat(path.join(root, 'settings', 'config.json'))?.isFile()
    ) {
      found.set(root, { root, kind: 'inbox', label: `Inbox · ${path.basename(root)}` });
    }
  }
  return [...found.values()];
}

export function normalizeProject(name: unknown): string {
  if (typeof name === 'string') {
    const trimmed = name.trim();
    if (projectNamePattern.test(trimmed)) return trimmed;
  }
  return DEFAULT_PROJECT;
}

function receiptFrontmatterField(text: string, key: string): string | undefined {
  const fields = /^---[ \t]*\r?\n([\s\S]*?)\r?\n---[ \t]*(?:\r?\n|$)/.exec(text)?.[1];
  if (!fields) return undefined;
  const match = new RegExp(`^${key}:[ \\t]*["']?([^"'\\r\\n]+)["']?`, 'm').exec(fields);
  return match?.[1]?.trim();
}

export function receiptStatus(text: string): TaskStatus {
  const status = receiptFrontmatterField(text, 'status');
  return status && (STATUSES as readonly string[]).includes(status) ? (status as TaskStatus) : 'needs-you';
}

function taskAt(workspace: WorkspaceRef, id: string): TaskRecord | undefined {
  const dir = path.join(workspace.root, '.inbox', 'tasks', id);
  if (!stat(dir)?.isDirectory()) return undefined;
  const receipt = path.join(dir, 'receipt.md');
  const receiptStat = stat(receipt);
  if (!receiptStat?.isFile()) return undefined;
  const meta =
    real(path.join(dir, '.run')) === path.join(dir, '.run')
      ? json<{ title?: unknown; fault?: unknown; project?: unknown }>(path.join(dir, '.run', 'session.json'))
      : {};
  const receiptText = fs.readFileSync(receipt, 'utf8');
  const fmProject = receiptFrontmatterField(receiptText, 'project');
  return {
    key: receipt,
    workspace,
    id,
    dir,
    receipt,
    request: path.join(dir, 'request.md'),
    replies: path.join(dir, 'replies.md'),
    attachments: path.join(dir, 'attachments'),
    scratch: path.join(dir, 'scratch'),
    progress: path.join(dir, '.run', 'progress.log'),
    title: typeof meta?.title === 'string' ? meta.title : '',
    project: normalizeProject(fmProject || meta?.project),
    fault: typeof meta?.fault === 'string' ? meta.fault : undefined,
    status: receiptStatus(receiptText),
    updated: receiptStat.mtimeMs,
  };
}

export interface TaskLookupStore {
  getTask(input: string | { key: string } | null | undefined): TaskRecord | undefined;
  workspaceFor?(file: string): WorkspaceRef | undefined;
}

function fileIdentity(info: fs.Stats | undefined): string | undefined {
  if (!info?.isFile() || !info.ino) return undefined;
  return `${info.dev}:${info.ino}`;
}

export class TaskStore implements TaskLookupStore {
  roots: RootInput[];
  home: string | undefined;
  workspaces: WorkspaceRef[] = [];
  tasks: TaskRecord[] = [];
  byKey: Map<string, TaskRecord> = new Map();
  byFileId: Map<string, TaskRecord> = new Map();

  constructor(roots: readonly RootInput[] = [], home?: string) {
    this.roots = [...roots];
    this.home = home;
    this.refresh();
  }

  refresh(): TaskRecord[] {
    this.workspaces = discoverWorkspaces(this.roots, this.home);
    const tasks: TaskRecord[] = [];
    const byFileId = new Map<string, TaskRecord>();
    for (const workspace of this.workspaces) {
      const dir = path.join(workspace.root, '.inbox', 'tasks');
      if (!stat(dir)?.isDirectory()) continue;
      for (const id of entries(dir)) {
        if (id.length > 120 || !taskID.test(id)) continue;
        try {
          const task = taskAt(workspace, id);
          if (task) {
            tasks.push(task);
            const fid = fileIdentity(stat(task.receipt));
            if (fid) byFileId.set(fid, task);
          }
        } catch (error) {
          if (!absent(error)) throw error;
        }
      }
    }
    this.tasks = tasks.sort((a, b) => b.updated - a.updated || a.id.localeCompare(b.id));
    this.byKey = new Map(tasks.map((task) => [task.key, task]));
    this.byFileId = byFileId;
    return this.tasks;
  }

  getTask(input: string | { key: string } | null | undefined): TaskRecord | undefined {
    if (!input) return undefined;
    if (typeof input === 'object') return this.byKey.get(input.key);
    let filePath = input;
    try {
      if (filePath.startsWith('file:')) filePath = localFilePath(filePath);
    } catch {
      return undefined;
    }
    const resolved = path.resolve(filePath);
    const physical = real(filePath);
    const direct = this.byKey.get(resolved) || (physical ? this.byKey.get(physical) : undefined);
    if (direct) return direct;
    const fid = fileIdentity(stat(physical || resolved));
    return fid ? this.byFileId.get(fid) : undefined;
  }

  projects(): ProjectGroup[] {
    const groups = new Map<string, ProjectGroup>();
    const ensure = (workspace: WorkspaceRef, name: string): ProjectGroup => {
      const norm = normalizeProject(name);
      const key = `${workspace.root}::${norm}`;
      let group = groups.get(key);
      if (!group) {
        const dir = path.join(workspace.root, 'projects', norm);
        group = {
          workspace,
          name: norm,
          dir,
          indexPath: path.join(dir, 'INDEX.md'),
          active: [],
          archived: [],
        };
        groups.set(key, group);
      }
      return group;
    };
    for (const workspace of this.workspaces) {
      const projDir = path.join(workspace.root, 'projects');
      if (stat(projDir)?.isDirectory()) {
        for (const name of entries(projDir)) {
          if (name.startsWith('.') || !projectNamePattern.test(name)) continue;
          if (stat(path.join(projDir, name))?.isDirectory()) ensure(workspace, name);
        }
      }
    }
    for (const task of this.tasks) {
      const group = ensure(task.workspace, task.project);
      if (task.status === 'closed') group.archived.push(task);
      else group.active.push(task);
    }
    return [...groups.values()].sort((a, b) => {
      if (a.name === DEFAULT_PROJECT && b.name !== DEFAULT_PROJECT) return 1;
      if (b.name === DEFAULT_PROJECT && a.name !== DEFAULT_PROJECT) return -1;
      return a.name.localeCompare(b.name) || a.workspace.root.localeCompare(b.workspace.root);
    });
  }

  workspaceFor(file: string): WorkspaceRef | undefined {
    const physical = real(file) || path.resolve(file);
    return this.workspaces.reduce<WorkspaceRef | undefined>(
      (best, workspace) =>
        inside(physical, workspace.root) && (!best || workspace.root.length > best.root.length)
          ? workspace
          : best,
      undefined,
    );
  }
}

function assertDirectory(dir: string, root: string): void {
  for (let current = dir; current !== root; current = path.dirname(current)) {
    if (!inside(current, root)) throw new CoreError('INVALID_LOCATION', { path: dir });
    const info = stat(current);
    if (info && !info.isDirectory()) throw new CoreError('INVALID_LOCATION', { path: dir });
  }
  if (real(root) !== root || !stat(root)?.isDirectory())
    throw new CoreError('INVALID_LOCATION', { path: dir });
}

function assertTask(task: TaskRecord | null | undefined): asserts task is TaskRecord {
  if (
    !task?.workspace?.root ||
    !taskID.test(task.id) ||
    task.dir !== path.join(task.workspace.root, '.inbox', 'tasks', task.id) ||
    task.receipt !== path.join(task.dir, 'receipt.md') ||
    !stat(task.receipt)?.isFile()
  ) {
    throw new CoreError('INVALID_LOCATION', { path: task?.receipt });
  }
  assertDirectory(task.dir, task.workspace.root);
}

export function readReceipt(task: TaskRecord): ReceiptSnapshot {
  assertTask(task);
  const text = fs.readFileSync(task.receipt, 'utf8');
  return { text, version: digest(text), answer: splitAnswer(text)?.answer || '' };
}

function queueReply(task: TaskRecord, answer: string): QueueReplyResult {
  if (!answer) throw new CoreError('EMPTY_REPLY');
  if (Buffer.byteLength(answer) > 8 * 1024 * 1024) throw new CoreError('REPLY_TOO_LARGE');
  assertTask(task);
  const id = digest(answer);
  const queue = path.join(task.dir, '.run', 'reply-inbox');
  assertDirectory(queue, task.workspace.root);
  try {
    atomicWrite(path.join(queue, `${id}.md`), answer);
    return { state: 'queued', id, duplicate: false };
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== 'EEXIST') throw error;
    return { state: 'queued', id, duplicate: true };
  }
}

export function queueSavedReply(task: TaskRecord, savedText: string): QueueReplyResult | undefined {
  const answer = splitAnswer(savedText)?.answer;
  if (answer) return queueReply(task, answer);
  return undefined;
}

export function submitReply(
  task: TaskRecord,
  text: string,
  { expectedVersion }: { expectedVersion?: string } = {},
): QueueReplyResult {
  const answer = text.trim();
  if (!answer) throw new CoreError('EMPTY_REPLY');
  const current = readReceipt(task);
  if (current.answer || (expectedVersion && current.version !== expectedVersion))
    throw new CoreError('CONFLICT');
  return queueReply(task, answer);
}

export function performAction(task: TaskRecord, action: TaskAction | string): QueueReplyResult {
  if (!VALID_ACTIONS.includes(action)) throw new CoreError('INVALID_ACTION');
  return submitReply(task, action);
}

function sanitizeDisplayName(filename?: string): string {
  const base = path.basename(String(filename || '').replaceAll('\\', '/'));
  let sanitized = '';
  for (const ch of base) {
    const code = ch.charCodeAt(0);
    sanitized += code < 0x20 || '<>:"/\\|?*'.includes(ch) ? '-' : ch;
  }
  const rawName = sanitized.slice(-160);
  return !rawName || rawName === '.' || rawName === '..' ? 'attachment.bin' : rawName;
}

function makeAttachment(
  dir: string,
  sourceDirectory: string,
  bytes: Uint8Array | Buffer,
  filename?: string,
): AttachmentResult {
  if (Buffer.byteLength(bytes) > 100 * 1024 * 1024) throw new CoreError('ATTACHMENT_TOO_LARGE');
  const name = sanitizeDisplayName(filename);
  const storedName = name.replace(/[^a-zA-Z0-9._-]/g, '-');
  const file = path.join(dir, `${randomUUID()}-${storedName}`);
  atomicWrite(file, bytes);
  const relative = path.relative(sourceDirectory, file).split(path.sep).join('/');
  const label = name.replace(/[[\]\\]/g, '\\$&');
  const image = /\.(png|jpe?g|gif|webp|svg)$/i.test(name);
  return { path: file, markdown: `${image ? '!' : ''}[${label}](${relative})` };
}

export type AttachmentContext = TaskRecord | { workspace: WorkspaceRef; dir?: undefined } | WorkspaceRef;

export function createAttachment(
  context: AttachmentContext | null | undefined,
  bytes: Uint8Array | Buffer,
  filename = 'attachment.bin',
): AttachmentResult {
  const workspace =
    context && 'workspace' in context ? context.workspace : (context as WorkspaceRef | undefined);
  if (!workspace?.root) throw new CoreError('INVALID_LOCATION');
  const taskDir = context && 'dir' in context ? context.dir : undefined;
  if (taskDir) assertTask(context as TaskRecord);
  const sourceDirectory = taskDir || workspace.root;
  if (!sourceDirectory) throw new CoreError('INVALID_LOCATION');
  // Keep pasted Markdown out of the top-level intake scan until new.md is saved.
  const dir = taskDir
    ? path.join(taskDir, 'attachments')
    : path.join(workspace.root, '.inbox', 'queue', '.attachments');
  assertDirectory(dir, workspace.root);
  return makeAttachment(dir, sourceDirectory, bytes, filename);
}

export function submitNew(
  workspace: WorkspaceRef,
  text: string,
  { attachments = [] }: { attachments?: readonly NewTaskAttachment[] } = {},
): SubmitNewResult {
  let body = text.trim();
  if (!body) throw new CoreError('EMPTY_REQUEST');
  const id = randomUUID();
  const dir = path.join(workspace.root, '.inbox', 'queue');
  const assets = path.join(dir, '.plugin-assets', id);
  const file = path.join(dir, `request-${id}.md`);
  assertDirectory(assets, workspace.root);
  try {
    const files = attachments.map((a) => makeAttachment(assets, dir, a.bytes, a.name));
    if (files.length) body += `\n\n## Attachments\n${files.map((a) => a.markdown).join('\n')}`;
    atomicWrite(file, `${body}\n`);
    return { path: file, state: 'written', id };
  } catch (error) {
    fs.rmSync(assets, { recursive: true, force: true });
    throw error;
  }
}

function localFilePath(value: string): string {
  try {
    const url = new URL(value);
    if (url.protocol !== 'file:' || (url.hostname && url.hostname !== 'localhost')) throw new Error();
    return fileURLToPath(url);
  } catch {
    throw new CoreError('INVALID_LINK');
  }
}

export function parseLink(href: string, sourcePath?: string, store?: TaskLookupStore): ParsedLink {
  if (typeof href !== 'string' || !href.trim()) throw new CoreError('INVALID_LINK');
  if (/^https?:\/\//i.test(href)) {
    try {
      new URL(href);
    } catch {
      throw new CoreError('INVALID_LINK');
    }
    return { kind: 'web', target: href, source: sourcePath };
  }
  const [destination = '', fragment = ''] = href.split('#', 2);
  const anchor = /^L([1-9]\d*)(?:-L([1-9]\d*))?$/i.exec(fragment);
  const suffix = /:([1-9]\d*)(?::([1-9]\d*))?$/.exec(destination);
  const value = suffix ? destination.slice(0, suffix.index) : destination;
  const line = anchor ? Number(anchor[1]) : suffix ? Number(suffix[1]) : undefined;
  const column = suffix?.[2] ? Number(suffix[2]) : undefined;
  const endLine = anchor?.[2] ? Number(anchor[2]) : undefined;
  if (
    [line, column, endLine].some((position) => position !== undefined && !Number.isSafeInteger(position)) ||
    (endLine !== undefined && line !== undefined && endLine < line)
  ) {
    throw new CoreError('INVALID_LINK');
  }
  const source = /^file:/i.test(sourcePath || '') && sourcePath ? localFilePath(sourcePath) : sourcePath;
  const physicalSource = source ? real(source) || source : source;
  const sourceTask = physicalSource ? store?.getTask(physicalSource) : undefined;
  const baseSource = sourceTask?.receipt || physicalSource;
  let target: string;
  if (/^file:/i.test(value)) {
    target = localFilePath(value);
  } else {
    if (!path.isAbsolute(value) && /^[a-z][a-z\d+.-]*:/i.test(value)) throw new CoreError('UNSUPPORTED_LINK');
    if (value.startsWith('//')) throw new CoreError('UNSUPPORTED_LINK');
    let decoded: string;
    try {
      decoded = decodeURIComponent(value).replace(/\\([() ])/g, '$1');
    } catch {
      throw new CoreError('INVALID_LINK');
    }
    if (decoded.includes('\0')) throw new CoreError('INVALID_LINK');
    if (path.isAbsolute(decoded)) {
      target = path.normalize(decoded);
      if (!real(target) && baseSource && store?.workspaceFor) {
        const workspace = store.workspaceFor(baseSource);
        if (workspace) {
          const candidate = path.resolve(workspace.root, decoded.replace(/^\/+/, ''));
          if (inside(candidate, workspace.root) && real(candidate)) target = candidate;
        }
      }
    } else if (!baseSource || !path.isAbsolute(baseSource)) {
      throw new CoreError('LINK_NEEDS_SOURCE');
    } else {
      target = decoded ? path.resolve(path.dirname(baseSource), decoded) : baseSource;
      if (decoded && !real(target) && store?.workspaceFor) {
        const workspace = store.workspaceFor(baseSource);
        if (workspace) {
          const candidate = path.resolve(workspace.root, decoded);
          if (inside(candidate, workspace.root) && real(candidate)) target = candidate;
        }
      }
    }
  }
  const physical = real(target);
  if (!physical) throw new CoreError('FILE_NOT_FOUND', { path: target });
  const task = store?.getTask(physical);
  if (task) return { kind: 'task', target: task.receipt, source, line, column, endLine, task };
  return { kind: 'file', target: physical, source, line, column, endLine };
}

export function readProgressTail(task: TaskRecord, maxLines = 200): string {
  if (!Number.isSafeInteger(maxLines) || maxLines < 1) return '';
  assertTask(task);
  const dir = path.join(task.dir, '.run');
  assertDirectory(dir, task.workspace.root);
  const file = path.join(dir, 'progress.log');
  const info = stat(file);
  if (!info) return '';
  if (!info.isFile()) throw new CoreError('INVALID_LOCATION', { path: file });
  let fd: number;
  try {
    fd = fs.openSync(file, fs.constants.O_RDONLY | (fs.constants.O_NOFOLLOW || 0));
  } catch (error) {
    if (absent(error)) return '';
    throw error;
  }
  try {
    const chunks: Buffer[] = [];
    let offset = fs.fstatSync(fd).size;
    let newlines = 0;
    // Read backward in chunks and decode once so a multibyte character can
    // straddle a chunk boundary. One extra newline distinguishes the last line.
    while (offset > 0 && newlines <= maxLines) {
      const length = Math.min(16 * 1024, offset);
      offset -= length;
      const chunk = Buffer.allocUnsafe(length);
      const count = fs.readSync(fd, chunk, 0, length, offset);
      for (let i = 0; i < count; i++) if (chunk[i] === 10) newlines++;
      chunks.push(chunk.subarray(0, count));
    }
    const text = Buffer.concat(chunks.reverse()).toString('utf8');
    if (!text) return '';
    const trailingNewline = text.endsWith('\n');
    const lines = text.split(/\r?\n/);
    if (trailingNewline) lines.pop();
    return lines.slice(-maxLines).join('\n') + (trailingNewline ? '\n' : '');
  } finally {
    fs.closeSync(fd);
  }
}
