import { apiRequest, discoverEndpoint, execApiCli, subscribeEvents } from './transport.ts';
import type {
  ApiAttachmentResponse,
  ApiEndpointInfo,
  ApiProgressView,
  ApiProjectSummary,
  ApiReceiptView,
  ApiResolveLinkResponse,
  ApiSearchMatch,
  ApiSubmitReplyResponse,
  ApiSubmitTaskPayload,
  ApiSubmitTaskResponse,
  ApiTaskDetail,
  ApiTaskSummary,
  ApiWorkspaceInfo,
  Disposable,
  EventSubscriptionHandlers,
  TaskAction,
} from './types.ts';

export interface InboxClientOptions {
  endpoint?: ApiEndpointInfo | null;
  bin?: string;
}

/**
 * InboxClient is the Client Interface v1 adapter for visual clients and external
 * integrations. It connects to the live watcher API (.inbox/state/api.json) when
 * running, and can fall back to `inbox api` JSON subcommands when stopped.
 */
export class InboxClient {
  readonly workspaceRoot: string;
  readonly explicitEndpoint: ApiEndpointInfo | null;
  readonly bin: string;

  constructor(workspaceRoot: string, { endpoint = null, bin = 'inbox' }: InboxClientOptions = {}) {
    this.workspaceRoot = workspaceRoot;
    this.explicitEndpoint = endpoint;
    this.bin = bin;
  }

  endpoint(): ApiEndpointInfo | null {
    return this.explicitEndpoint || discoverEndpoint(this.workspaceRoot);
  }

  async call<T>(method: string, apiPath: string, body?: unknown, cliFallback?: () => T): Promise<T> {
    const ep = this.endpoint();
    if (ep) return apiRequest<T>(ep, method, apiPath, body);
    if (cliFallback) return cliFallback();
    throw new Error('Inbox watcher API is unavailable');
  }

  workspace(): Promise<ApiWorkspaceInfo> {
    return this.call('GET', '/v1/workspace', undefined, () =>
      execApiCli<ApiWorkspaceInfo>(this.workspaceRoot, ['workspace'], { bin: this.bin }),
    );
  }

  async listProjects(): Promise<ApiProjectSummary[]> {
    const res = await this.call<{ projects?: ApiProjectSummary[] }>('GET', '/v1/projects', undefined, () =>
      execApiCli<{ projects?: ApiProjectSummary[] }>(this.workspaceRoot, ['projects'], { bin: this.bin }),
    );
    return res?.projects || [];
  }

  async listTasks(status = ''): Promise<ApiTaskSummary[]> {
    const query = status ? `?status=${encodeURIComponent(status)}` : '';
    const args = status ? ['list', '--status', status] : ['list'];
    const res = await this.call<{ tasks?: ApiTaskSummary[] }>('GET', `/v1/tasks${query}`, undefined, () =>
      execApiCli<{ tasks?: ApiTaskSummary[] }>(this.workspaceRoot, args, { bin: this.bin }),
    );
    return res?.tasks || [];
  }

  getTask(id: string): Promise<ApiTaskDetail> {
    return this.call('GET', `/v1/tasks/${encodeURIComponent(id)}`, undefined, () =>
      execApiCli<ApiTaskDetail>(this.workspaceRoot, ['get', id], { bin: this.bin }),
    );
  }

  getReceipt(id: string): Promise<ApiReceiptView> {
    return this.call('GET', `/v1/tasks/${encodeURIComponent(id)}/receipt`, undefined, () =>
      execApiCli<ApiReceiptView>(this.workspaceRoot, ['receipt', id], { bin: this.bin }),
    );
  }

  getProgress(id: string, tail = 200): Promise<ApiProgressView> {
    return this.call(
      'GET',
      `/v1/tasks/${encodeURIComponent(id)}/progress?tail=${encodeURIComponent(String(tail))}`,
      undefined,
      () =>
        execApiCli<ApiProgressView>(this.workspaceRoot, ['progress', '--tail', String(tail), id], {
          bin: this.bin,
        }),
    );
  }

  submitTask(payload: ApiSubmitTaskPayload): Promise<ApiSubmitTaskResponse> {
    return this.call('POST', '/v1/tasks', payload, () => {
      const args = ['submit'];
      if (payload.id) args.push('--id', payload.id);
      if (payload.project) args.push('--project', payload.project);
      if (payload.goal) args.push('--goal', payload.goal);
      if (payload.engine) args.push('--engine', payload.engine);
      if (payload.model) args.push('--model', payload.model);
      if (payload.plugin) args.push('--plugin', payload.plugin);
      return execApiCli<ApiSubmitTaskResponse>(this.workspaceRoot, args, {
        bin: this.bin,
        input: payload.text || '',
      });
    });
  }

  submitReply(
    id: string,
    text: string,
    { expectedVersion }: { expectedVersion?: string } = {},
  ): Promise<ApiSubmitReplyResponse> {
    return this.call(
      'POST',
      `/v1/tasks/${encodeURIComponent(id)}/replies`,
      { text, expected_version: expectedVersion || '' },
      () => {
        const args = ['reply', id];
        if (expectedVersion) args.push('--expected-version', expectedVersion);
        return execApiCli<ApiSubmitReplyResponse>(this.workspaceRoot, args, { bin: this.bin, input: text });
      },
    );
  }

  performAction(
    id: string,
    action: TaskAction,
    { expectedVersion }: { expectedVersion?: string } = {},
  ): Promise<ApiSubmitReplyResponse> {
    return this.call(
      'POST',
      `/v1/tasks/${encodeURIComponent(id)}/actions`,
      { action, expected_version: expectedVersion || '' },
      () => {
        const args = ['action', id];
        if (expectedVersion) args.push('--expected-version', expectedVersion);
        args.push(action);
        return execApiCli<ApiSubmitReplyResponse>(this.workspaceRoot, args, { bin: this.bin });
      },
    );
  }

  createAttachment(
    taskIdOrNew: string | undefined,
    { name, bytes, sourcePath }: { name?: string; bytes?: Uint8Array | Buffer; sourcePath?: string },
  ): Promise<ApiAttachmentResponse> {
    const target = !taskIdOrNew || taskIdOrNew === 'new' ? 'new' : taskIdOrNew;
    const apiPath =
      target === 'new' ? '/v1/attachments' : `/v1/tasks/${encodeURIComponent(target)}/attachments`;
    const body: { name?: string; source_path?: string; content_base64?: string } = { name };
    if (sourcePath) body.source_path = sourcePath;
    else body.content_base64 = Buffer.from(bytes || []).toString('base64');
    return this.call('POST', apiPath, body, () => {
      const args = ['attach', '--task', target];
      if (name) args.push('--name', name);
      if (sourcePath) args.push('--file', sourcePath);
      return execApiCli<ApiAttachmentResponse>(this.workspaceRoot, args, {
        bin: this.bin,
        input: sourcePath ? undefined : Buffer.from(bytes || []),
      });
    });
  }

  resolveLink(href: string, source = ''): Promise<ApiResolveLinkResponse> {
    return this.call('POST', '/v1/links/resolve', { href, source }, () =>
      execApiCli<ApiResolveLinkResponse>(
        this.workspaceRoot,
        ['resolve-link', '--href', href, '--source', source],
        { bin: this.bin },
      ),
    );
  }

  async search(query: string, project = ''): Promise<ApiSearchMatch[]> {
    const params = new URLSearchParams({ q: query });
    if (project) params.set('project', project);
    const args = ['search'];
    if (project) args.push('--project', project);
    args.push(query);
    const res = await this.call<{ matches?: ApiSearchMatch[] }>(
      'GET',
      `/v1/search?${params.toString()}`,
      undefined,
      () => execApiCli<{ matches?: ApiSearchMatch[] }>(this.workspaceRoot, args, { bin: this.bin }),
    );
    return res?.matches || [];
  }

  subscribeEvents(handlers: EventSubscriptionHandlers): Disposable | null {
    const ep = this.endpoint();
    if (!ep) return null;
    return subscribeEvents(ep, handlers);
  }
}
