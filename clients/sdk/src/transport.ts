import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { CoreError } from './messages.ts';
import type { ApiEndpointInfo, Disposable, EventSubscriptionHandlers, InboxEvent } from './types.ts';

interface ApiErrorPayload {
  error?: {
    code?: string;
    message?: string;
  };
}

export interface ApiError extends Error {
  status?: number;
  code?: string;
}

export function discoverEndpoint(root: string): ApiEndpointInfo | null {
  try {
    const raw = fs.readFileSync(path.join(root, '.inbox', 'state', 'api.json'), 'utf8');
    const info = JSON.parse(raw) as Partial<ApiEndpointInfo> | null;
    if (info?.protocol_version !== 1) return null;
    if (info.transport === 'unix' && info.socket) return info as ApiEndpointInfo;
    if (info.transport === 'tcp' && info.url) return info as ApiEndpointInfo;
    return null;
  } catch {
    return null;
  }
}

function buildRequestOptions(
  endpoint: ApiEndpointInfo,
  method: string,
  apiPath: string,
  bodyText?: string,
): http.RequestOptions & { headers: Record<string, string | number> } {
  const headers: Record<string, string | number> = { Accept: 'application/json' };
  if (endpoint.token) headers.Authorization = `Bearer ${endpoint.token}`;
  if (bodyText !== undefined) {
    headers['Content-Type'] = 'application/json';
    headers['Content-Length'] = Buffer.byteLength(bodyText);
  }
  if (endpoint.transport === 'unix') {
    return { socketPath: endpoint.socket, path: apiPath, method, headers };
  }
  const url = new URL(apiPath, endpoint.url);
  return {
    hostname: url.hostname,
    port: url.port,
    path: `${url.pathname}${url.search}`,
    method,
    headers,
  };
}

function mapHttpError(status: number, payload: ApiErrorPayload | null): Error {
  const message = payload?.error?.message || `HTTP ${status}`;
  if (status === 409) return new CoreError('CONFLICT', { detail: message });
  if (status === 404) return new CoreError('FILE_NOT_FOUND', { path: message });
  if (status === 413) return new CoreError('ATTACHMENT_TOO_LARGE', { detail: message });
  const err: ApiError = new Error(message);
  err.status = status;
  err.code = payload?.error?.code || 'API_ERROR';
  return err;
}

export function apiRequest<T = unknown>(
  endpoint: ApiEndpointInfo,
  method: string,
  apiPath: string,
  body?: unknown,
): Promise<T> {
  const bodyText = body === undefined ? undefined : JSON.stringify(body);
  const options = buildRequestOptions(endpoint, method, apiPath, bodyText);
  return new Promise<T>((resolve, reject) => {
    const req = http.request(options, (res) => {
      const chunks: Buffer[] = [];
      res.on('data', (chunk: Buffer | string) => {
        chunks.push(typeof chunk === 'string' ? Buffer.from(chunk) : chunk);
      });
      res.on('end', () => {
        const text = Buffer.concat(chunks).toString('utf8');
        let parsed: unknown = null;
        if (text) {
          try {
            parsed = JSON.parse(text);
          } catch {
            /* non-JSON body */
          }
        }
        const statusCode = res.statusCode ?? 500;
        if (statusCode >= 200 && statusCode < 300) resolve(parsed as T);
        else reject(mapHttpError(statusCode, parsed as ApiErrorPayload | null));
      });
    });
    req.on('error', reject);
    if (bodyText !== undefined) req.write(bodyText);
    req.end();
  });
}

export function subscribeEvents(
  endpoint: ApiEndpointInfo,
  { onEvent, onError, onClose }: EventSubscriptionHandlers = {},
): Disposable {
  const options = buildRequestOptions(endpoint, 'GET', '/v1/events');
  options.headers.Accept = 'text/event-stream';
  let closed = false;
  const req = http.request(options, (res) => {
    if (res.statusCode !== 200) {
      res.resume();
      onError?.(new Error(`SSE failed with HTTP ${res.statusCode}`));
      return;
    }
    let buffer = '';
    res.setEncoding('utf8');
    res.on('data', (chunk: string) => {
      buffer += chunk;
      let sep = buffer.indexOf('\n\n');
      while (sep >= 0) {
        const frame = buffer.slice(0, sep);
        buffer = buffer.slice(sep + 2);
        const dataLines = frame
          .split(/\r?\n/)
          .filter((line) => line.startsWith('data:'))
          .map((line) => line.slice(5).trim());
        if (dataLines.length > 0) {
          try {
            const event = JSON.parse(dataLines.join('\n')) as InboxEvent;
            onEvent?.(event);
          } catch {
            /* ignore malformed frame */
          }
        }
        sep = buffer.indexOf('\n\n');
      }
    });
    res.on('end', () => {
      if (!closed) onClose?.();
    });
    res.on('error', (err) => {
      if (!closed) onError?.(err);
    });
  });
  req.on('error', (err) => {
    if (!closed) onError?.(err);
  });
  req.end();
  return {
    dispose() {
      closed = true;
      req.destroy();
    },
  };
}

export function execApiCli<T = unknown>(
  root: string,
  args: string[],
  { bin = 'inbox', input }: { bin?: string; input?: string | Buffer } = {},
): T {
  const stdout = execFileSync(bin, ['--workspace', root, 'api', ...args], {
    encoding: 'utf8',
    input,
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  return (stdout.trim() ? JSON.parse(stdout) : null) as T;
}
