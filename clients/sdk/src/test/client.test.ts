import fs from 'node:fs';
import http from 'node:http';
import type { AddressInfo } from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { afterEach, expect, test } from 'vitest';
import { discoverEndpoint, InboxClient, type InboxEvent } from '../index.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});

test('InboxClient communicates over Client Interface v1 HTTP+SSE with Bearer auth', async () => {
  const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-sdk-api-')));
  cleanups.push(() => fs.rmSync(root, { recursive: true, force: true }));
  fs.mkdirSync(path.join(root, '.inbox', 'state'), { recursive: true });

  const token = 'test-secret-token';
  const sseClients: http.ServerResponse[] = [];

  const server = http.createServer((req, res) => {
    if (req.headers.authorization !== `Bearer ${token}`) {
      res.writeHead(401, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: { code: 'unauthorized', message: 'bad token' } }));
      return;
    }
    if (req.url === '/v1/events') {
      res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
      res.write(`event: workspace.ready\ndata: ${JSON.stringify({ type: 'workspace.ready' })}\n\n`);
      sseClients.push(res);
      return;
    }
    const chunks: Buffer[] = [];
    req.on('data', (c: Buffer) => chunks.push(c));
    req.on('end', () => {
      const body = chunks.length
        ? (JSON.parse(Buffer.concat(chunks).toString('utf8')) as Record<string, unknown>)
        : null;
      if (req.url === '/v1/tasks') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ tasks: [{ id: 'demo', status: 'needs-you', title: 'Demo' }] }));
      } else if (req.url === '/v1/tasks/demo/replies') {
        if (body?.expected_version === 'stale') {
          res.writeHead(409, { 'Content-Type': 'application/json' });
          res.end(JSON.stringify({ error: { code: 'conflict', message: 'receipt changed' } }));
          return;
        }
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ id: 'abc', task_id: 'demo', state: 'queued', duplicate: false }));
      } else if (req.url === '/v1/links/resolve') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ kind: 'file', target: '/tmp/report.md', line: 12 }));
      } else {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ ok: true }));
      }
    });
  });

  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  cleanups.push(() => {
    for (const c of sseClients) c.end();
    server.closeAllConnections?.();
    server.close();
  });

  const { port } = server.address() as AddressInfo;
  fs.writeFileSync(
    path.join(root, '.inbox', 'state', 'api.json'),
    JSON.stringify({
      protocol_version: 1,
      transport: 'tcp',
      url: `http://127.0.0.1:${port}`,
      token,
    }),
  );

  const ep = discoverEndpoint(root);
  expect(ep?.protocol_version).toBe(1);

  const client = new InboxClient(root);
  const tasks = await client.listTasks();
  expect(tasks).toHaveLength(1);
  expect(tasks[0]?.id).toBe('demo');

  const queued = await client.submitReply('demo', 'Ship it', { expectedVersion: 'v1' });
  expect(queued.state).toBe('queued');

  await expect(client.submitReply('demo', 'Old', { expectedVersion: 'stale' })).rejects.toMatchObject({
    code: 'CONFLICT',
  });

  const resolved = await client.resolveLink('report.md#L12', '/tmp/receipt.md');
  expect(resolved.kind).toBe('file');
  expect(resolved.line).toBe(12);

  // Verify SSE event delivery.
  const events: InboxEvent[] = [];
  const sub = await new Promise<{ dispose(): void }>((resolve, reject) => {
    const handle = client.subscribeEvents({
      onEvent(ev) {
        events.push(ev);
        if (events.length === 1) {
          sseClients[0]?.write(
            `event: receipt.published\ndata: ${JSON.stringify({ type: 'receipt.published', task_id: 'demo', status: 'review' })}\n\n`,
          );
        } else if (events.length === 2 && handle) {
          resolve(handle);
        }
      },
      onError: reject,
    });
  });
  sub.dispose();
  expect(events[0]?.type).toBe('workspace.ready');
  expect(events[1]?.type).toBe('receipt.published');
  expect(events[1]?.task_id).toBe('demo');
});
