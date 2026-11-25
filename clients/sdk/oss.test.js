'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const core = require('./index');

function createFixture(t) {
  const base = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-oss-core-')));
  t.after(() => fs.rmSync(base, { recursive: true, force: true }));
  const home = path.join(base, 'home');
  const workspace = path.join(home, 'inbox');
  const taskDir = path.join(workspace, 'tasks', 'demo-task');
  fs.mkdirSync(path.join(taskDir, '.run'), { recursive: true });
  fs.mkdirSync(path.join(workspace, 'settings'), { recursive: true });
  fs.writeFileSync(path.join(workspace, 'settings', 'config.json'), '{}');
  fs.writeFileSync(path.join(taskDir, '.run', 'session.json'), JSON.stringify({ title: 'Demo Task' }));
  fs.writeFileSync(
    path.join(taskDir, 'receipt.md'),
    '---\nstatus: needs-you\n---\n\n# Demo Task\n\n## Your reply\n\n<!-- Write your reply below -->\n',
  );
  return { base, home, workspace, taskDir, receipt: path.join(taskDir, 'receipt.md') };
}

test('PROTOCOL_VERSION is 1 and exports expected OSS API', () => {
  assert.equal(core.PROTOCOL_VERSION, 1);
  assert.deepEqual(core.STATUSES, ['needs-you', 'your-todo', 'running', 'review', 'later', 'closed']);
  assert.equal(typeof core.discoverWorkspaces, 'function');
  assert.equal(typeof core.createAttachment, 'function');
  assert.equal(typeof core.parseLink, 'function');
  assert.equal(typeof core.readProgressTail, 'function');
  assert.equal(typeof core.queueSavedReply, 'function');
  assert.equal(typeof core.localize, 'function');
  assert.equal(typeof core.localizeError, 'function');
});

test('discoverWorkspaces finds configured roots and ~/inbox, never ~/box', t => {
  const { base, home, workspace } = createFixture(t);
  const legacyBox = path.join(home, 'box');
  fs.mkdirSync(path.join(legacyBox, 'tasks'), { recursive: true });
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
  const roots = workspaces.map(item => item.root);
  assert.deepEqual(roots, [workspace, extra]);
  assert.equal(roots.includes(legacyBox), false);
  assert.equal(workspaces[0].kind, 'inbox');
  assert.equal(workspaces[0].label, 'Inbox · inbox');
});

test('TaskStore loads valid tasks, parses statuses, and ignores invalid IDs', t => {
  const { home, workspace, receipt } = createFixture(t);
  const runningDir = path.join(workspace, 'tasks', 'run-2');
  fs.mkdirSync(runningDir, { recursive: true });
  fs.writeFileSync(path.join(runningDir, 'receipt.md'), '---\nstatus: running\n---\n\nBody\n');

  const badStatusDir = path.join(workspace, 'tasks', 'fallback-3');
  fs.mkdirSync(badStatusDir, { recursive: true });
  fs.writeFileSync(path.join(badStatusDir, 'receipt.md'), '---\nstatus: unknown-state\n---\n\nBody\n');

  const invalidIdDir = path.join(workspace, 'tasks', 'Bad_ID');
  fs.mkdirSync(invalidIdDir, { recursive: true });
  fs.writeFileSync(path.join(invalidIdDir, 'receipt.md'), '---\nstatus: running\n---\n');

  const store = new core.TaskStore([], home);
  assert.equal(store.tasks.length, 3);
  const demo = store.getTask(receipt);
  assert.equal(demo.id, 'demo-task');
  assert.equal(demo.title, 'Demo Task');
  assert.equal(demo.status, 'needs-you');
  assert.equal(store.getTask(pathToFileURL(receipt).href).id, 'demo-task');
  assert.equal(store.getTask(demo).id, 'demo-task');
  assert.equal(store.getTask(path.join(runningDir, 'receipt.md')).status, 'running');
  assert.equal(store.getTask(path.join(badStatusDir, 'receipt.md')).status, 'needs-you');
  assert.equal(store.getTask(path.join(invalidIdDir, 'receipt.md')), undefined);
  assert.equal(store.workspaceFor(receipt).root, workspace);
});

test('createAttachment writes relative Markdown links without editor-specific schemes', t => {
  const { home, workspace, taskDir, receipt } = createFixture(t);
  const store = new core.TaskStore([], home);
  const task = store.getTask(receipt);

  const image = core.createAttachment(task, Buffer.from([137, 80, 78, 71]), 'screen [1].png');
  assert.match(image.markdown, /^!\[screen \\\[1\\\]\.png\]\(attachments\/[0-9a-f-]+-screen--1-\.png\)$/);
  assert.equal(image.markdown.includes('vscode://'), false);
  assert.equal(path.dirname(image.path), path.join(taskDir, 'attachments'));
  assert.deepEqual(fs.readFileSync(image.path), Buffer.from([137, 80, 78, 71]));

  const textFile = core.createAttachment(task, Buffer.from('hello world'), 'notes.txt');
  assert.match(textFile.markdown, /^\[notes\.txt\]\(attachments\/[0-9a-f-]+-notes\.txt\)$/);
  assert.equal(fs.readFileSync(textFile.path, 'utf8'), 'hello world');

  const newDoc = core.createAttachment({ workspace: task.workspace }, Buffer.from('pasted'), 'clip.txt');
  assert.match(newDoc.markdown, /^\[clip\.txt\]\(inbox\/\.attachments\/[0-9a-f-]+-clip\.txt\)$/);
  assert.equal(path.dirname(newDoc.path), path.join(workspace, 'inbox', '.attachments'));
  assert.equal(fs.existsSync(path.join(workspace, 'inbox', 'clip.txt')), false);

  const dotName = core.createAttachment(task, Buffer.from('dot'), '..');
  assert.match(dotName.markdown, /^\[attachment\.bin\]\(attachments\/[0-9a-f-]+-attachment\.bin\)$/);

  assert.throws(() => core.createAttachment(null, Buffer.from('x'), 'a.txt'), err => err.code === 'INVALID_LOCATION');
});

test('parseLink handles relative paths, file:// URIs with line/range/col, web URLs, and tasks', t => {
  const { home, taskDir, receipt } = createFixture(t);
  const store = new core.TaskStore([], home);
  const report = path.join(taskDir, 'attachments', 'my report.md');
  fs.mkdirSync(path.dirname(report), { recursive: true });
  fs.writeFileSync(report, 'line1\nline2\n');

  const rel = core.parseLink('attachments/my%20report.md#L10-L20', receipt, store);
  assert.equal(rel.kind, 'file');
  assert.equal(rel.target, report);
  assert.equal(rel.line, 10);
  assert.equal(rel.endLine, 20);

  const relCol = core.parseLink('attachments/my%20report.md:10:2', receipt, store);
  assert.equal(relCol.kind, 'file');
  assert.equal(relCol.target, report);
  assert.equal(relCol.line, 10);
  assert.equal(relCol.column, 2);

  const fileUrl = pathToFileURL(report).href;
  const hashLine = core.parseLink(`${fileUrl}#L10`, receipt, store);
  assert.equal(hashLine.kind, 'file');
  assert.equal(hashLine.target, report);
  assert.equal(hashLine.line, 10);
  assert.equal(hashLine.endLine, undefined);

  const hashRange = core.parseLink(`${fileUrl}#L10-L20`, receipt, store);
  assert.equal(hashRange.line, 10);
  assert.equal(hashRange.endLine, 20);

  const colonLine = core.parseLink(`${fileUrl}:10`, receipt, store);
  assert.equal(colonLine.line, 10);
  assert.equal(colonLine.column, undefined);

  const colonLineCol = core.parseLink(`${fileUrl}:10:2`, receipt, store);
  assert.equal(colonLineCol.line, 10);
  assert.equal(colonLineCol.column, 2);

  const taskLink = core.parseLink(pathToFileURL(receipt).href, report, store);
  assert.equal(taskLink.kind, 'task');
  assert.equal(taskLink.task.id, 'demo-task');

  const web = core.parseLink('https://example.com/docs?q=1', receipt, store);
  assert.equal(web.kind, 'web');
  assert.equal(web.target, 'https://example.com/docs?q=1');

  assert.throws(() => core.parseLink(`${fileUrl}#L20-L10`, receipt, store), err => err.code === 'INVALID_LINK');
  assert.throws(() => core.parseLink('custom-scheme://open/item', receipt, store), err => err.code === 'UNSUPPORTED_LINK');
  assert.throws(() => core.parseLink('attachments/my%20report.md', '', store), err => err.code === 'LINK_NEEDS_SOURCE');
  assert.throws(() => core.parseLink('attachments/missing.md', receipt, store), err => err.code === 'FILE_NOT_FOUND');
});

test('readProgressTail reads recent lines across chunk boundaries and rejects symlinks', t => {
  const { base, home, taskDir, receipt } = createFixture(t);
  const store = new core.TaskStore([], home);
  const task = store.getTask(receipt);

  assert.equal(core.readProgressTail(task, 10), '');
  assert.equal(core.readProgressTail(task, 0), '');

  const lines = [];
  for (let i = 1; i <= 400; i++) {
    lines.push(`line-${i}-进度日志-${'数据'.repeat(20)}`);
  }
  const progressFile = path.join(taskDir, '.run', 'progress.log');
  fs.writeFileSync(progressFile, lines.join('\n') + '\n', 'utf8');

  const tail = core.readProgressTail(task, 5);
  assert.equal(tail, lines.slice(-5).join('\n') + '\n');

  fs.writeFileSync(progressFile, 'first\nsecond\nthird', 'utf8');
  assert.equal(core.readProgressTail(task, 2), 'second\nthird');

  const outside = path.join(base, 'outside.log');
  fs.writeFileSync(outside, 'secret\n');
  fs.rmSync(progressFile);
  fs.symlinkSync(outside, progressFile);
  assert.throws(() => core.readProgressTail(task, 5), err => err.code === 'INVALID_LOCATION');
});

test('localize and localizeError support English and Chinese messages', () => {
  assert.equal(core.localize('en', 'status.needs-you'), 'Needs you');
  assert.equal(core.localize('zh', 'status.needs-you'), '待处理');
  assert.equal(core.localize('zh-CN', 'status.running'), '进行中');
  assert.equal(core.localize('fr', 'status.closed'), 'Closed');

  for (const status of core.STATUSES) {
    assert.notEqual(core.localize('en', `status.${status}`), `status.${status}`);
    assert.notEqual(core.localize('zh', `status.${status}`), `status.${status}`);
  }
  for (const code of Object.keys(core.ERROR_CODES)) {
    assert.notEqual(core.localize('en', code), code);
    assert.notEqual(core.localize('zh', code), code);
  }

  const err = new core.CoreError('FILE_NOT_FOUND', { path: '/tmp/missing.md' });
  assert.equal(core.localizeError(err, 'en'), 'The file could not be found. (/tmp/missing.md)');
  assert.equal(core.localizeError(err, 'zh-CN'), '找不到文件。 (/tmp/missing.md)');
  assert.equal(core.localizeError(new Error('boom'), 'en'), 'Inbox could not access the file.');
});

test('reply queueing, conflict checks, task actions, and new request submission work atomically', t => {
  const { home, taskDir, receipt } = createFixture(t);
  const store = new core.TaskStore([], home);
  const task = store.getTask(receipt);

  const emptyText = fs.readFileSync(receipt, 'utf8');
  assert.equal(core.queueSavedReply(task, emptyText), undefined);

  const fenced = '---\nstatus: needs-you\n---\n\n```md\n## Your reply\nnot a reply\n```\n';
  assert.equal(core.queueSavedReply(task, fenced), undefined);

  const savedZh = '---\nstatus: needs-you\n---\n\n## 你的答复\n\n请继续处理。\n';
  const first = core.queueSavedReply(task, savedZh);
  assert.equal(first.state, 'queued');
  assert.equal(first.duplicate, false);
  const queuedFile = path.join(taskDir, '.run', 'reply-inbox', `${first.id}.md`);
  assert.equal(fs.readFileSync(queuedFile, 'utf8'), '请继续处理。');

  const second = core.queueSavedReply(task, savedZh);
  assert.equal(second.state, 'queued');
  assert.equal(second.duplicate, true);
  assert.equal(second.id, first.id);

  const current = core.readReceipt(task);
  assert.throws(() => core.submitReply(task, 'next', { expectedVersion: 'stale-version' }), err => err.code === 'CONFLICT');
  const submitted = core.submitReply(task, 'next reply', { expectedVersion: current.version });
  assert.equal(submitted.state, 'queued');

  const actionResult = core.performAction(task, 'later');
  assert.equal(actionResult.state, 'queued');
  assert.equal(fs.readFileSync(path.join(taskDir, '.run', 'reply-inbox', `${actionResult.id}.md`), 'utf8'), 'later');
  assert.throws(() => core.performAction(task, 'invalid'), err => err.code === 'INVALID_ACTION');

  const created = core.submitNew(task.workspace, 'New task body', {
    attachments: [{ name: 'spec.txt', bytes: Buffer.from('spec content') }],
  });
  assert.equal(created.state, 'written');
  const reqText = fs.readFileSync(created.path, 'utf8');
  assert.match(reqText, /New task body/);
  assert.match(reqText, /\[spec\.txt\]\(\.plugin-assets\//);
});
