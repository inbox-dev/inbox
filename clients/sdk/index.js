'use strict';

const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { randomUUID } = require('node:crypto');
const { fileURLToPath } = require('node:url');
const { digest, inside, real, json, entries, atomicWrite, splitAnswer, NavigationGate } = require('./files');
const { STATUSES, ERROR_CODES, CoreError, localize, localizeError } = require('./messages');
const { InboxClient } = require('./client');
const { discoverEndpoint, subscribeEvents } = require('./transport');

const PROTOCOL_VERSION = 1;
const taskID = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
const absent = error => error.code === 'ENOENT' || error.code === 'ENOTDIR';

function stat(file) {
  try { return fs.lstatSync(file); }
  catch (error) { if (!absent(error)) throw error; }
}

function discoverWorkspaces(roots = [], home = os.homedir()) {
  const found = new Map();
  for (const input of [...(roots || []), path.join(home, 'inbox')]) {
    const supplied = typeof input === 'string' ? input : input?.root;
    if (!supplied) continue;
    const expanded = supplied === '~' ? home
      : /^~[/\\]/.test(supplied) ? path.resolve(home, supplied.slice(2)) : path.resolve(supplied);
    const root = real(expanded);
    if (!root || found.has(root) || !stat(root)?.isDirectory()) continue;
    if (stat(path.join(root, 'tasks'))?.isDirectory() || stat(path.join(root, 'settings', 'config.json'))?.isFile()) {
      found.set(root, { root, kind: 'inbox', label: `Inbox · ${path.basename(root)}` });
    }
  }
  return [...found.values()];
}

function receiptStatus(text) {
  const fields = /^---[ \t]*\r?\n([\s\S]*?)\r?\n---[ \t]*(?:\r?\n|$)/.exec(text)?.[1];
  const status = fields && /^status:[ \t]*["']?([a-z-]+)/m.exec(fields)?.[1];
  return STATUSES.includes(status) ? status : 'needs-you';
}

function taskAt(workspace, id) {
  const dir = path.join(workspace.root, 'tasks', id);
  if (!stat(dir)?.isDirectory()) return;
  const receipt = path.join(dir, 'receipt.md');
  const receiptStat = stat(receipt);
  if (!receiptStat?.isFile()) return;
  const meta = real(path.join(dir, '.run')) === path.join(dir, '.run') ? json(path.join(dir, '.run', 'session.json')) : {};
  return {
    key: receipt, workspace, id, dir, receipt,
    request: path.join(dir, 'request.md'),
    replies: path.join(dir, 'replies.md'),
    attachments: path.join(dir, 'attachments'),
    scratch: path.join(dir, 'scratch'),
    progress: path.join(dir, '.run', 'progress.log'),
    title: typeof meta?.title === 'string' ? meta.title : '',
    status: receiptStatus(fs.readFileSync(receipt, 'utf8')),
    updated: receiptStat.mtimeMs,
  };
}

class TaskStore {
  constructor(roots, home) {
    this.roots = roots;
    this.home = home;
    this.workspaces = [];
    this.tasks = [];
    this.byKey = new Map();
    this.refresh();
  }

  refresh() {
    this.workspaces = discoverWorkspaces(this.roots, this.home);
    const tasks = [];
    for (const workspace of this.workspaces) {
      const dir = path.join(workspace.root, 'tasks');
      if (!stat(dir)?.isDirectory()) continue;
      for (const id of entries(dir)) {
        if (id.length > 120 || !taskID.test(id)) continue;
        try {
          const task = taskAt(workspace, id);
          if (task) tasks.push(task);
        } catch (error) {
          if (!absent(error)) throw error;
        }
      }
    }
    this.tasks = tasks.sort((a, b) => b.updated - a.updated || a.id.localeCompare(b.id));
    this.byKey = new Map(tasks.map(task => [task.key, task]));
    return this.tasks;
  }

  getTask(input) {
    if (!input) return;
    if (typeof input === 'object') return this.byKey.get(input.key);
    try { if (input.startsWith('file:')) input = localFilePath(input); }
    catch { return; }
    return this.byKey.get(path.resolve(input)) || this.byKey.get(real(input));
  }

  workspaceFor(file) {
    const physical = real(file) || path.resolve(file);
    return this.workspaces.reduce((best, workspace) => (
      inside(physical, workspace.root) && (!best || workspace.root.length > best.root.length) ? workspace : best
    ), undefined);
  }
}

function assertDirectory(dir, root) {
  for (let current = dir; current !== root; current = path.dirname(current)) {
    if (!inside(current, root)) throw new CoreError('INVALID_LOCATION', { path: dir });
    const info = stat(current);
    if (info && !info.isDirectory()) throw new CoreError('INVALID_LOCATION', { path: dir });
  }
  if (real(root) !== root || !stat(root)?.isDirectory()) throw new CoreError('INVALID_LOCATION', { path: dir });
}

function assertTask(task) {
  if (!task?.workspace?.root || !taskID.test(task.id) || task.dir !== path.join(task.workspace.root, 'tasks', task.id)
      || task.receipt !== path.join(task.dir, 'receipt.md') || !stat(task.receipt)?.isFile()) {
    throw new CoreError('INVALID_LOCATION', { path: task?.receipt });
  }
  assertDirectory(task.dir, task.workspace.root);
}

function readReceipt(task) {
  assertTask(task);
  const text = fs.readFileSync(task.receipt, 'utf8');
  return { text, version: digest(text), answer: splitAnswer(text)?.answer || '' };
}

function queueReply(task, answer) {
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
    if (error.code !== 'EEXIST') throw error;
    return { state: 'queued', id, duplicate: true };
  }
}

function queueSavedReply(task, savedText) {
  const answer = splitAnswer(savedText)?.answer;
  if (answer) return queueReply(task, answer);
}

function submitReply(task, text, { expectedVersion } = {}) {
  const answer = text.trim();
  if (!answer) throw new CoreError('EMPTY_REPLY');
  const current = readReceipt(task);
  if (current.answer || (expectedVersion && current.version !== expectedVersion)) throw new CoreError('CONFLICT');
  return queueReply(task, answer);
}

function performAction(task, action) {
  if (!['close', 'later', 'now', 'restore', 'stop'].includes(action)) throw new CoreError('INVALID_ACTION');
  return submitReply(task, action);
}

function makeAttachment(dir, sourceDirectory, bytes, filename) {
  if (Buffer.byteLength(bytes) > 100 * 1024 * 1024) throw new CoreError('ATTACHMENT_TOO_LARGE');
  const rawName = path.basename(String(filename || '').replaceAll('\\', '/')).replace(/[\x00-\x1f<>:"/\\|?*]/g, '-').slice(-160);
  const name = !rawName || rawName === '.' || rawName === '..' ? 'attachment.bin' : rawName;
  const storedName = name.replace(/[^a-zA-Z0-9._-]/g, '-');
  const file = path.join(dir, `${randomUUID()}-${storedName}`);
  atomicWrite(file, bytes);
  const relative = path.relative(sourceDirectory, file).split(path.sep).join('/');
  const label = name.replace(/[\[\]\\]/g, '\\$&');
  const image = /\.(png|jpe?g|gif|webp|svg)$/i.test(name);
  return { path: file, markdown: `${image ? '!' : ''}[${label}](${relative})` };
}

function createAttachment(context, bytes, filename = 'attachment.bin') {
  const workspace = context?.workspace || context;
  if (!workspace?.root) throw new CoreError('INVALID_LOCATION');
  if (context.dir) assertTask(context);
  const sourceDirectory = context.dir || workspace.root;
  if (!sourceDirectory) throw new CoreError('INVALID_LOCATION');
  // Keep pasted Markdown out of the top-level intake scan until new.md is saved.
  const dir = context.dir ? path.join(context.dir, 'attachments') : path.join(workspace.root, 'inbox', '.attachments');
  assertDirectory(dir, workspace.root);
  return makeAttachment(dir, sourceDirectory, bytes, filename);
}

function submitNew(workspace, text, { attachments = [] } = {}) {
  let body = text.trim();
  if (!body) throw new CoreError('EMPTY_REQUEST');
  const id = randomUUID();
  const dir = path.join(workspace.root, 'inbox');
  const assets = path.join(dir, '.plugin-assets', id);
  const file = path.join(dir, `request-${id}.md`);
  assertDirectory(assets, workspace.root);
  try {
    const files = attachments.map(a => makeAttachment(assets, dir, a.bytes, a.name));
    if (files.length) body += '\n\n## Attachments\n' + files.map(a => a.markdown).join('\n');
    atomicWrite(file, body + '\n');
    return { path: file, state: 'written', id };
  } catch (error) {
    fs.rmSync(assets, { recursive: true, force: true });
    throw error;
  }
}

function localFilePath(value) {
  try {
    const url = new URL(value);
    if (url.protocol !== 'file:' || (url.hostname && url.hostname !== 'localhost')) throw new Error();
    return fileURLToPath(url);
  } catch {
    throw new CoreError('INVALID_LINK');
  }
}

function parseLink(href, sourcePath, store) {
  if (typeof href !== 'string' || !href.trim()) throw new CoreError('INVALID_LINK');
  if (/^https?:\/\//i.test(href)) {
    try { new URL(href); } catch { throw new CoreError('INVALID_LINK'); }
    return { kind: 'web', target: href, source: sourcePath };
  }
  const [destination, fragment] = href.split('#', 2);
  const anchor = /^L([1-9]\d*)(?:-L([1-9]\d*))?$/i.exec(fragment);
  const suffix = /:([1-9]\d*)(?::([1-9]\d*))?$/.exec(destination);
  const value = suffix ? destination.slice(0, suffix.index) : destination;
  const line = anchor ? Number(anchor[1]) : suffix ? Number(suffix[1]) : undefined;
  const column = suffix?.[2] ? Number(suffix[2]) : undefined;
  const endLine = anchor?.[2] ? Number(anchor[2]) : undefined;
  if ([line, column, endLine].some(position => position !== undefined && !Number.isSafeInteger(position)) || endLine < line) {
    throw new CoreError('INVALID_LINK');
  }
  const source = /^file:/i.test(sourcePath || '') ? localFilePath(sourcePath) : sourcePath;
  const physicalSource = source ? (real(source) || source) : source;
  let target;
  if (/^file:/i.test(value)) target = localFilePath(value);
  else {
    if (!path.isAbsolute(value) && /^[a-z][a-z\d+.-]*:/i.test(value)) throw new CoreError('UNSUPPORTED_LINK');
    if (value.startsWith('//')) throw new CoreError('UNSUPPORTED_LINK');
    let decoded;
    try { decoded = decodeURIComponent(value).replace(/\\([() ])/g, '$1'); }
    catch { throw new CoreError('INVALID_LINK'); }
    if (decoded.includes('\0')) throw new CoreError('INVALID_LINK');
    if (path.isAbsolute(decoded)) {
      target = path.normalize(decoded);
      if (!real(target) && physicalSource && store) {
        const workspace = store.workspaceFor(physicalSource);
        if (workspace) {
          const candidate = path.resolve(workspace.root, decoded.replace(/^\/+/, ''));
          if (inside(candidate, workspace.root) && real(candidate)) target = candidate;
        }
      }
    }
    else if (!physicalSource || !path.isAbsolute(physicalSource)) throw new CoreError('LINK_NEEDS_SOURCE');
    else target = decoded ? path.resolve(path.dirname(physicalSource), decoded) : physicalSource;
  }
  const physical = real(target);
  if (!physical) throw new CoreError('FILE_NOT_FOUND', { path: target });
  const task = store?.getTask(physical);
  if (task) return { kind: 'task', target: task.receipt, source, line, column, endLine, task };
  return { kind: 'file', target: physical, source, line, column, endLine };
}

function readProgressTail(task, maxLines = 200) {
  if (!Number.isSafeInteger(maxLines) || maxLines < 1) return '';
  assertTask(task);
  const dir = path.join(task.dir, '.run');
  assertDirectory(dir, task.workspace.root);
  const file = path.join(dir, 'progress.log');
  const info = stat(file);
  if (!info) return '';
  if (!info.isFile()) throw new CoreError('INVALID_LOCATION', { path: file });
  let fd;
  try {
    fd = fs.openSync(file, fs.constants.O_RDONLY | (fs.constants.O_NOFOLLOW || 0));
  } catch (error) {
    if (absent(error)) return '';
    throw error;
  }
  try {
    const chunks = [];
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

module.exports = {
  PROTOCOL_VERSION, STATUSES, ERROR_CODES, CoreError, localize, localizeError,
  InboxClient, discoverEndpoint, subscribeEvents,
  discoverWorkspaces, TaskStore, splitAnswer, receiptStatus, readReceipt, submitReply,
  queueSavedReply, performAction, submitNew, createAttachment, parseLink, readProgressTail, NavigationGate,
};
