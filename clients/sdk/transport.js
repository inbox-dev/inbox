'use strict';

const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { execFileSync } = require('node:child_process');
const { CoreError } = require('./messages');

function discoverEndpoint(root) {
  try {
    const raw = fs.readFileSync(path.join(root, '.state', 'api.json'), 'utf8');
    const info = JSON.parse(raw);
    if (!info || info.protocol_version !== 1) return null;
    if (info.transport === 'unix' && info.socket) return info;
    if (info.transport === 'tcp' && info.url) return info;
    return null;
  } catch {
    return null;
  }
}

function buildRequestOptions(endpoint, method, apiPath, bodyText) {
  const headers = { Accept: 'application/json' };
  if (endpoint.token) headers.Authorization = `Bearer ${endpoint.token}`;
  if (bodyText !== undefined) {
    headers['Content-Type'] = 'application/json';
    headers['Content-Length'] = Buffer.byteLength(bodyText);
  }
  if (endpoint.transport === 'unix') {
    return { socketPath: endpoint.socket, path: apiPath, method, headers };
  }
  const url = new URL(apiPath, endpoint.url);
  return { hostname: url.hostname, port: url.port, path: `${url.pathname}${url.search}`, method, headers };
}

function mapHttpError(status, payload) {
  const message = payload?.error?.message || `HTTP ${status}`;
  if (status === 409) return new CoreError('CONFLICT', { detail: message });
  if (status === 404) return new CoreError('FILE_NOT_FOUND', { path: message });
  if (status === 413) return new CoreError('ATTACHMENT_TOO_LARGE', { detail: message });
  const err = new Error(message);
  err.status = status;
  err.code = payload?.error?.code || 'API_ERROR';
  return err;
}

function apiRequest(endpoint, method, apiPath, body) {
  const bodyText = body === undefined ? undefined : JSON.stringify(body);
  const options = buildRequestOptions(endpoint, method, apiPath, bodyText);
  return new Promise((resolve, reject) => {
    const req = http.request(options, res => {
      const chunks = [];
      res.on('data', chunk => chunks.push(chunk));
      res.on('end', () => {
        const text = Buffer.concat(chunks).toString('utf8');
        let parsed = null;
        if (text) {
          try { parsed = JSON.parse(text); } catch { /* non-JSON body */ }
        }
        if (res.statusCode >= 200 && res.statusCode < 300) resolve(parsed);
        else reject(mapHttpError(res.statusCode, parsed));
      });
    });
    req.on('error', reject);
    if (bodyText !== undefined) req.write(bodyText);
    req.end();
  });
}

function subscribeEvents(endpoint, { onEvent, onError, onClose } = {}) {
  const options = buildRequestOptions(endpoint, 'GET', '/v1/events');
  options.headers.Accept = 'text/event-stream';
  let closed = false;
  const req = http.request(options, res => {
    if (res.statusCode !== 200) {
      res.resume();
      onError?.(new Error(`SSE failed with HTTP ${res.statusCode}`));
      return;
    }
    let buffer = '';
    res.setEncoding('utf8');
    res.on('data', chunk => {
      buffer += chunk;
      let sep;
      while ((sep = buffer.indexOf('\n\n')) >= 0) {
        const frame = buffer.slice(0, sep);
        buffer = buffer.slice(sep + 2);
        const dataLines = frame.split(/\r?\n/)
          .filter(line => line.startsWith('data:'))
          .map(line => line.slice(5).trim());
        if (!dataLines.length) continue;
        try {
          const event = JSON.parse(dataLines.join('\n'));
          onEvent?.(event);
        } catch { /* ignore malformed frame */ }
      }
    });
    res.on('end', () => { if (!closed) onClose?.(); });
    res.on('error', err => { if (!closed) onError?.(err); });
  });
  req.on('error', err => { if (!closed) onError?.(err); });
  req.end();
  return {
    dispose() {
      closed = true;
      req.destroy();
    },
  };
}

function execApiCli(root, args, { bin = 'inbox', input } = {}) {
  const stdout = execFileSync(bin, ['--workspace', root, 'api', ...args], {
    encoding: 'utf8',
    input,
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  return stdout.trim() ? JSON.parse(stdout) : null;
}

module.exports = { discoverEndpoint, apiRequest, subscribeEvents, execApiCli };
