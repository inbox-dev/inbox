import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { afterEach, expect, test } from 'vitest';
import * as core from '../index.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});

function createFixture() {
  const base = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-oss-core-')));
  cleanups.push(() => fs.rmSync(base, { recursive: true, force: true }));
  const home = path.join(base, 'home');
  const workspace = path.join(home, 'inbox');
  const taskDir = path.join(workspace, '.inbox', 'tasks', 'demo-task');
  fs.mkdirSync(path.join(taskDir, '.run'), { recursive: true });
  fs.mkdirSync(path.join(workspace, 'settings'), { recursive: true });
  fs.writeFileSync(path.join(workspace, 'settings', 'config.json'), '{}');
  fs.writeFileSync(
    path.join(taskDir, '.run', 'session.json'),
    JSON.stringify({ title: 'Demo Task', project: 'inbox' }),
  );
  fs.writeFileSync(
    path.join(taskDir, 'receipt.md'),
    '---\nstatus: needs-you\n---\n\n# Demo Task\n\n## Your reply\n\n<!-- Write your reply below -->\n',
  );
  return { base, home, workspace, taskDir, receipt: path.join(taskDir, 'receipt.md') };
}

test('PROTOCOL_VERSION is 1 and exports expected OSS API', () => {
  expect(core.PROTOCOL_VERSION).toBe(1);
  expect(core.STATUSES).toEqual(['needs-you', 'your-todo', 'running', 'review', 'later', 'closed']);
  expect(typeof core.discoverWorkspaces).toBe('function');
  expect(typeof core.createAttachment).toBe('function');
  expect(typeof core.parseLink).toBe('function');
  expect(typeof core.readProgressTail).toBe('function');
  expect(typeof core.queueSavedReply).toBe('function');
  expect(typeof core.localize).toBe('function');
  expect(typeof core.localizeError).toBe('function');
});

test('discoverWorkspaces finds configured roots and ~/inbox, never ~/box', () => {
  const { base, home, workspace } = createFixture();
  const legacyBox = path.join(home, 'box');
  fs.mkdirSync(path.join(legacyBox, '.inbox', 'tasks'), { recursive: true });
  fs.mkdirSync(path.join(legacyBox, '.box'), { recursive: true });
  fs.mkdirSync(path.join(legacyBox, 'settings'), { recursive: true });
  fs.writeFileSync(path.join(legacyBox, 'settings', 'config.json'), '{}');

  const extra = path.join(base, 'extra-ws');
  fs.mkdirSync(path.join(extra, 'settings'), { recursive: true });
  fs.writeFileSync(path.join(extra, 'settings', 'config.json'), '{}');

  const emptyDir = path.join(base, 'not-a-workspace');
  fs.mkdirSync(emptyDir, { recursive: true });

  const linkToExtra = path.join(base, 'extra-link');
  fs.symlinkSync(extra, linkToExtra);

  const workspaces = core.discoverWorkspaces(['~/inbox', extra, linkToExtra, { root: emptyDir }, null], home);
  const roots = workspaces.map((item) => item.root);
  expect(roots).toEqual([workspace, extra]);
  expect(roots.includes(legacyBox)).toBe(false);
  expect(workspaces[0]?.kind).toBe('inbox');
  expect(workspaces[0]?.label).toBe('Inbox · inbox');
});

test('TaskStore loads valid tasks, parses statuses, and ignores invalid IDs', () => {
  const { home, workspace, receipt } = createFixture();
  const runningDir = path.join(workspace, '.inbox', 'tasks', 'run-2');
  fs.mkdirSync(runningDir, { recursive: true });
  fs.writeFileSync(path.join(runningDir, 'receipt.md'), '---\nstatus: running\n---\n\nBody\n');

  const badStatusDir = path.join(workspace, '.inbox', 'tasks', 'fallback-3');
  fs.mkdirSync(badStatusDir, { recursive: true });
  fs.writeFileSync(path.join(badStatusDir, 'receipt.md'), '---\nstatus: unknown-state\n---\n\nBody\n');

  const invalidIdDir = path.join(workspace, '.inbox', 'tasks', 'Bad_ID');
  fs.mkdirSync(invalidIdDir, { recursive: true });
  fs.writeFileSync(path.join(invalidIdDir, 'receipt.md'), '---\nstatus: running\n---\n');

  const store = new core.TaskStore([], home);
  expect(store.tasks).toHaveLength(3);
  const demo = store.getTask(receipt)!;
  expect(demo.id).toBe('demo-task');
  expect(demo.title).toBe('Demo Task');
  expect(demo.project).toBe('inbox');
  expect(demo.status).toBe('needs-you');
  expect(store.projects().map((p) => p.name)).toEqual(['inbox', '_general']);
  expect(store.getTask(pathToFileURL(receipt).href)?.id).toBe('demo-task');
  expect(store.getTask(demo)?.id).toBe('demo-task');
  expect(store.getTask(path.join(runningDir, 'receipt.md'))?.status).toBe('running');
  expect(store.getTask(path.join(badStatusDir, 'receipt.md'))?.status).toBe('needs-you');
  expect(store.getTask(path.join(invalidIdDir, 'receipt.md'))).toBeUndefined();
  expect(store.workspaceFor(receipt)?.root).toBe(workspace);
});

test('createAttachment writes relative Markdown links without editor-specific schemes', () => {
  const { home, workspace, taskDir, receipt } = createFixture();
  const store = new core.TaskStore([], home);
  const task = store.getTask(receipt)!;

  const image = core.createAttachment(task, Buffer.from([137, 80, 78, 71]), 'screen [1].png');
  expect(image.markdown).toMatch(/^!\[screen \\\[1\\\]\.png\]\(attachments\/[0-9a-f-]+-screen--1-\.png\)$/);
  expect(image.markdown.includes('vscode://')).toBe(false);
  expect(path.dirname(image.path)).toBe(path.join(taskDir, 'attachments'));
  expect(fs.readFileSync(image.path)).toEqual(Buffer.from([137, 80, 78, 71]));

  const textFile = core.createAttachment(task, Buffer.from('hello world'), 'notes.txt');
  expect(textFile.markdown).toMatch(/^\[notes\.txt\]\(attachments\/[0-9a-f-]+-notes\.txt\)$/);
  expect(fs.readFileSync(textFile.path, 'utf8')).toBe('hello world');

  const newDoc = core.createAttachment({ workspace: task.workspace }, Buffer.from('pasted'), 'clip.txt');
  expect(newDoc.markdown).toMatch(/^\[clip\.txt\]\(\.inbox\/queue\/\.attachments\/[0-9a-f-]+-clip\.txt\)$/);
  expect(path.dirname(newDoc.path)).toBe(path.join(workspace, '.inbox', 'queue', '.attachments'));
  expect(fs.existsSync(path.join(workspace, '.inbox', 'queue', 'clip.txt'))).toBe(false);

  const dotName = core.createAttachment(task, Buffer.from('dot'), '..');
  expect(dotName.markdown).toMatch(/^\[attachment\.bin\]\(attachments\/[0-9a-f-]+-attachment\.bin\)$/);

  expect(() => core.createAttachment(null, Buffer.from('x'), 'a.txt')).toThrowError(
    expect.objectContaining({ code: 'INVALID_LOCATION' }),
  );
});

test('parseLink handles relative paths, file:// URIs with line/range/col, web URLs, and tasks', () => {
  const { home, taskDir, receipt } = createFixture();
  const store = new core.TaskStore([], home);
  const report = path.join(taskDir, 'attachments', 'my report.md');
  fs.mkdirSync(path.dirname(report), { recursive: true });
  fs.writeFileSync(report, 'line1\nline2\n');

  const rel = core.parseLink('attachments/my%20report.md#L10-L20', receipt, store);
  expect(rel.kind).toBe('file');
  if (rel.kind === 'file') {
    expect(rel.target).toBe(report);
    expect(rel.line).toBe(10);
    expect(rel.endLine).toBe(20);
  }

  const relCol = core.parseLink('attachments/my%20report.md:10:2', receipt, store);
  if (relCol.kind === 'file') {
    expect(relCol.target).toBe(report);
    expect(relCol.line).toBe(10);
    expect(relCol.column).toBe(2);
  }

  const fileUrl = pathToFileURL(report).href;
  const hashLine = core.parseLink(`${fileUrl}#L10`, receipt, store);
  if (hashLine.kind === 'file') {
    expect(hashLine.target).toBe(report);
    expect(hashLine.line).toBe(10);
    expect(hashLine.endLine).toBeUndefined();
  }

  const hashRange = core.parseLink(`${fileUrl}#L10-L20`, receipt, store);
  if (hashRange.kind === 'file') {
    expect(hashRange.line).toBe(10);
    expect(hashRange.endLine).toBe(20);
  }

  const colonLine = core.parseLink(`${fileUrl}:10`, receipt, store);
  if (colonLine.kind === 'file') {
    expect(colonLine.line).toBe(10);
    expect(colonLine.column).toBeUndefined();
  }

  const colonLineCol = core.parseLink(`${fileUrl}:10:2`, receipt, store);
  if (colonLineCol.kind === 'file') {
    expect(colonLineCol.line).toBe(10);
    expect(colonLineCol.column).toBe(2);
  }

  const taskLink = core.parseLink(pathToFileURL(receipt).href, report, store);
  expect(taskLink.kind).toBe('task');
  if (taskLink.kind === 'task') {
    expect(taskLink.task.id).toBe('demo-task');
  }

  const web = core.parseLink('https://example.com/docs?q=1', receipt, store);
  expect(web.kind).toBe('web');
  expect(web.target).toBe('https://example.com/docs?q=1');

  expect(() => core.parseLink(`${fileUrl}#L20-L10`, receipt, store)).toThrowError(
    expect.objectContaining({ code: 'INVALID_LINK' }),
  );
  expect(() => core.parseLink('custom-scheme://open/item', receipt, store)).toThrowError(
    expect.objectContaining({ code: 'UNSUPPORTED_LINK' }),
  );
  expect(() => core.parseLink('attachments/my%20report.md', '', store)).toThrowError(
    expect.objectContaining({ code: 'LINK_NEEDS_SOURCE' }),
  );
  expect(() => core.parseLink('attachments/missing.md', receipt, store)).toThrowError(
    expect.objectContaining({ code: 'FILE_NOT_FOUND' }),
  );
});

test('readProgressTail reads recent lines across chunk boundaries and rejects symlinks', () => {
  const { base, home, taskDir, receipt } = createFixture();
  const store = new core.TaskStore([], home);
  const task = store.getTask(receipt)!;

  expect(core.readProgressTail(task, 10)).toBe('');
  expect(core.readProgressTail(task, 0)).toBe('');

  const lines: string[] = [];
  for (let i = 1; i <= 400; i++) {
    lines.push(`line-${i}-进度日志-${'数据'.repeat(20)}`);
  }
  const progressFile = path.join(taskDir, '.run', 'progress.log');
  fs.writeFileSync(progressFile, `${lines.join('\n')}\n`, 'utf8');

  const tail = core.readProgressTail(task, 5);
  expect(tail).toBe(`${lines.slice(-5).join('\n')}\n`);

  fs.writeFileSync(progressFile, 'first\nsecond\nthird', 'utf8');
  expect(core.readProgressTail(task, 2)).toBe('second\nthird');

  const outside = path.join(base, 'outside.log');
  fs.writeFileSync(outside, 'secret\n');
  fs.rmSync(progressFile);
  fs.symlinkSync(outside, progressFile);
  expect(() => core.readProgressTail(task, 5)).toThrowError(
    expect.objectContaining({ code: 'INVALID_LOCATION' }),
  );
});

test('localize and localizeError support English and Chinese messages', () => {
  expect(core.localize('en', 'status.needs-you')).toBe('Needs you');
  expect(core.localize('zh', 'status.needs-you')).toBe('待你决定');
  expect(core.localize('zh-CN', 'status.running')).toBe('进行中');
  expect(core.localize('fr', 'status.closed')).toBe('Archived');

  for (const status of core.STATUSES) {
    expect(core.localize('en', `status.${status}`)).not.toBe(`status.${status}`);
    expect(core.localize('zh', `status.${status}`)).not.toBe(`status.${status}`);
  }
  for (const code of Object.keys(core.ERROR_CODES)) {
    expect(core.localize('en', code)).not.toBe(code);
    expect(core.localize('zh', code)).not.toBe(code);
  }

  const err = new core.CoreError('FILE_NOT_FOUND', { path: '/tmp/missing.md' });
  expect(core.localizeError(err, 'en')).toBe('The file could not be found. (/tmp/missing.md)');
  expect(core.localizeError(err, 'zh-CN')).toBe('找不到文件。 (/tmp/missing.md)');
  expect(core.localizeError(new Error('boom'), 'en')).toBe('Inbox could not access the file.');
});

test('reply queueing, conflict checks, task actions, and new request submission work atomically', () => {
  const { home, taskDir, receipt } = createFixture();
  const store = new core.TaskStore([], home);
  const task = store.getTask(receipt)!;

  const emptyText = fs.readFileSync(receipt, 'utf8');
  expect(core.queueSavedReply(task, emptyText)).toBeUndefined();

  const fenced = '---\nstatus: needs-you\n---\n\n```md\n## Your reply\nnot a reply\n```\n';
  expect(core.queueSavedReply(task, fenced)).toBeUndefined();

  const savedZh = '---\nstatus: needs-you\n---\n\n## 你的答复\n\n请继续处理。\n';
  const first = core.queueSavedReply(task, savedZh)!;
  expect(first.state).toBe('queued');
  expect(first.duplicate).toBe(false);
  const queuedFile = path.join(taskDir, '.run', 'reply-inbox', `${first.id}.md`);
  expect(fs.readFileSync(queuedFile, 'utf8')).toBe('请继续处理。');

  const second = core.queueSavedReply(task, savedZh)!;
  expect(second.state).toBe('queued');
  expect(second.duplicate).toBe(true);
  expect(second.id).toBe(first.id);

  const current = core.readReceipt(task);
  expect(() => core.submitReply(task, 'next', { expectedVersion: 'stale-version' })).toThrowError(
    expect.objectContaining({ code: 'CONFLICT' }),
  );
  const submitted = core.submitReply(task, 'next reply', { expectedVersion: current.version });
  expect(submitted.state).toBe('queued');

  const actionResult = core.performAction(task, 'later');
  expect(actionResult.state).toBe('queued');
  expect(fs.readFileSync(path.join(taskDir, '.run', 'reply-inbox', `${actionResult.id}.md`), 'utf8')).toBe(
    'later',
  );
  expect(() => core.performAction(task, 'invalid')).toThrowError(
    expect.objectContaining({ code: 'INVALID_ACTION' }),
  );

  const created = core.submitNew(task.workspace, 'New task body', {
    attachments: [{ name: 'spec.txt', bytes: Buffer.from('spec content') }],
  });
  expect(created.state).toBe('written');
  const reqText = fs.readFileSync(created.path, 'utf8');
  expect(reqText).toMatch(/New task body/);
  expect(reqText).toMatch(/\[spec\.txt\]\(\.plugin-assets\//);
});
