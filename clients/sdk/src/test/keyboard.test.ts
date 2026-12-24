import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, expect, test } from 'vitest';
import {
  availableTaskActions,
  extractReceiptLinks,
  extractTaskIdFromPath,
  findVisibleTaskPath,
  findVisibleTaskRelPath,
  listSwitchableTasks,
  performAction,
  pickNextPendingTask,
  TaskStore,
} from '../index.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});

test('extractReceiptLinks ranks current artifacts above earlier <details> artifacts, tasks, other links, and logs', () => {
  const md = [
    '---',
    'status: needs-you',
    '---',
    '## 摘要',
    'See [Other Ref](/docs/guide.md) and child [Subtask](/.inbox/tasks/child-1/receipt.md).',
    '```md',
    '[Ignored In Fence](/ignored.md)',
    '```',
    '## 产物',
    '- [Current Report](/projects/demo/artifacts/report.html)',
    '<details>',
    '<summary>更早产物（1）</summary>',
    '- [Old Draft](/.inbox/tasks/alpha/scratch/old.md)',
    '</details>',
    '- [Space Path](</projects/demo/artifacts/my file.md>)',
    '## 会话',
    '进度：[progress.log](/.inbox/tasks/alpha/.run/progress.log) · 对话：[chat.md](/.inbox/tasks/alpha/.run/chat.md)',
    '## 回复',
    '[Ignored In Reply](/ignored-reply.md)',
  ].join('\n');

  const links = extractReceiptLinks(md);
  expect(links.map((l) => [l.label, l.group, Boolean(l.earlier)])).toEqual([
    ['Current Report', 'artifact', false],
    ['Space Path', 'artifact', false],
    ['Old Draft', 'artifact', true],
    ['Subtask', 'task', false],
    ['Other Ref', 'other', false],
    ['progress.log', 'log', false],
    ['chat.md', 'log', false],
  ]);
});

test('availableTaskActions returns English-only actions per status and performAction supports idea, pin, and legacy keep', () => {
  expect(availableTaskActions('needs-you')).toEqual(['close', 'later', 'idea', 'pin']);
  expect(availableTaskActions('your-todo')).toEqual(['close', 'later', 'idea', 'pin']);
  expect(availableTaskActions('review')).toEqual(['close', 'later', 'idea', 'pin']);
  expect(availableTaskActions('running')).toEqual(['stop']);
  expect(availableTaskActions('later')).toEqual(['now', 'idea', 'pin', 'close']);
  expect(availableTaskActions('closed')).toEqual(['restore']);

  const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-sdk-kb-')));
  cleanups.push(() => fs.rmSync(root, { recursive: true, force: true }));
  const taskDir = path.join(root, '.inbox', 'tasks', 'alpha');
  fs.mkdirSync(path.join(taskDir, '.run'), { recursive: true });
  fs.writeFileSync(path.join(taskDir, 'receipt.md'), '---\nstatus: needs-you\n---\n## 摘要\nHi\n\n## 回复\n');
  fs.writeFileSync(
    path.join(taskDir, '.run', 'session.json'),
    JSON.stringify({ title: 'Alpha', project: 'inbox' }),
  );

  const store = new TaskStore([root], root);
  const task = store.tasks[0]!;
  for (const action of ['idea', 'pin', 'keep'] as const) {
    const res = performAction(task, action);
    expect(res.state).toBe('queued');
    const queuedFile = path.join(taskDir, '.run', 'reply-inbox', `${res.id}.md`);
    expect(fs.readFileSync(queuedFile, 'utf8')).toBe(action);
  }
  expect(() => performAction(task, '存底')).toThrow();
});

test('extractTaskIdFromPath, findVisibleTaskPath, listSwitchableTasks, and pickNextPendingTask', () => {
  const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-sdk-kb2-')));
  cleanups.push(() => fs.rmSync(root, { recursive: true, force: true }));
  fs.mkdirSync(path.join(root, 'action'), { recursive: true });
  fs.mkdirSync(path.join(root, 'done'), { recursive: true });

  const mk = (id: string, status: string, folder: string) => {
    const dir = path.join(root, '.inbox', 'tasks', id);
    fs.mkdirSync(path.join(dir, '.run'), { recursive: true });
    const receipt = path.join(dir, 'receipt.md');
    fs.writeFileSync(receipt, `---\nstatus: ${status}\n---\n## 摘要\n${id}\n\n## 回复\n`);
    fs.writeFileSync(path.join(dir, '.run', 'session.json'), JSON.stringify({ title: id, project: 'inbox' }));
    fs.linkSync(receipt, path.join(root, folder, `${id}-view.md`));
    return dir;
  };

  const dirA = mk('task-a', 'needs-you', 'action');
  mk('task-b', 'review', 'done');

  expect(extractTaskIdFromPath(path.join(dirA, 'scratch', 'out.md'), root)).toBe('task-a');
  expect(extractTaskIdFromPath(path.join(dirA, '.run', 'progress.log'), root)).toBe('task-a');
  expect(extractTaskIdFromPath(path.join(root, 'projects', 'demo', 'report.md'), root)).toBeUndefined();

  const store = new TaskStore([root], root);
  const taskA = store.tasks.find((t) => t.id === 'task-a')!;
  expect(findVisibleTaskPath(taskA)).toBe(path.join(root, 'action', 'task-a-view.md'));
  expect(findVisibleTaskRelPath(taskA, root)).toBe('action/task-a-view.md');

  const items = listSwitchableTasks(store.tasks, 'task-a', true);
  expect(items.map((i) => i.task?.id ?? i.kind)).toEqual(['task-b', 'task-a', 'new']);
  expect(pickNextPendingTask(store.tasks, 'task-a')?.id).toBe('task-b');
});
