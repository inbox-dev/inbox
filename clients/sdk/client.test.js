'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('node:http');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { InboxClient, discoverEndpoint } = require('./index');

test('InboxClient communicates over Client Interface v1 HTTP+SSE with Bearer auth', async t => {
  const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-sdk-api-')));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  fs.mkdirSync(path.join(root, '.state'), { recursive: true });

  const token = 'test-secret-token';
  const received = [];
  const sseClients = [];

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
    const chunks = [];
    req.on('data', c => chunks.push(c));
    req.on('end', () => {
      const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString('utf8')) : null;
      received.push({ method: req.method, url: req.url, body });
      if (req.url === '/v1/tasks') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ tasks: [{ id: 'demo', status: 'needs-you', title: 'Demo' }] }));
      } else if (req.url === '/v1/tasks/demo/replies') {
        if (body.expected_version === 'stale') {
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

  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => {
    for (const c of sseClients) c.end();
    server.closeAllConnections?.();
    server.close();
  });

  const { port } = server.address();
  fs.writeFileSync(path.join(root, '.state', 'api.json'), JSON.stringify({
    protocol_version: 1,
    transport: 'tcp',
    url: `http://127.0.0.1:${port}`,
    token,
  }));

  const ep = discoverEndpoint(root);
  assert.equal(ep.protocol_version, 1);

  const client = new InboxClient(root);
  const tasks = await client.listTasks();
  assert.equal(tasks.length, 1);
  assert.equal(tasks[0].id, 'demo');

  const queued = await client.submitReply('demo', 'Ship it', { expectedVersion: 'v1' });
  assert.equal(queued.state, 'queued');

  await assert.rejects(() => client.submitReply('demo', 'Old', { expectedVersion: 'stale' }), err => err.code === 'CONFLICT');

  const resolved = await client.resolveLink('report.md#L12', '/tmp/receipt.md');
  assert.equal(resolved.kind, 'file');
  assert.equal(resolved.line, 12);

  // Verify SSE event delivery.
  const events = [];
  const sub = await new Promise((resolve, reject) => {
    const handle = client.subscribeEvents({
      onEvent(ev) {
        events.push(ev);
        if (events.length === 1) {
          sseClients[0].write(`event: receipt.published\ndata: ${JSON.stringify({ type: 'receipt.published', task_id: 'demo', status: 'review' })}\n\n`);
        } else if (events.length === 2) {
          resolve(handle);
        }
      },
      onError: reject,
    });
  });
  sub.dispose();
  assert.equal(events[0].type, 'workspace.ready');
  assert.equal(events[1].type, 'receipt.published');
  assert.equal(events[1].task_id, 'demo');
});
