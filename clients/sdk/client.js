'use strict';

const { discoverEndpoint, apiRequest, subscribeEvents, execApiCli } = require('./transport');

/**
 * InboxClient is the Client Interface v1 adapter for visual clients and external
 * integrations. It connects to the live watcher API (.state/api.json) when
 * running, and can fall back to `inbox api` JSON subcommands when stopped.
 */
class InboxClient {
  constructor(workspaceRoot, { endpoint, bin = 'inbox' } = {}) {
    this.workspaceRoot = workspaceRoot;
    this.explicitEndpoint = endpoint || null;
    this.bin = bin;
  }

  endpoint() {
    return this.explicitEndpoint || discoverEndpoint(this.workspaceRoot);
  }

  async call(method, apiPath, body, cliFallback) {
    const ep = this.endpoint();
    if (ep) return apiRequest(ep, method, apiPath, body);
    if (cliFallback) return cliFallback();
    throw new Error('Inbox watcher API is unavailable');
  }

  workspace() {
    return this.call('GET', '/v1/workspace', undefined, () => execApiCli(this.workspaceRoot, ['workspace'], { bin: this.bin }));
  }

  async listTasks(status = '') {
    const query = status ? `?status=${encodeURIComponent(status)}` : '';
    const args = status ? ['list', '--status', status] : ['list'];
    const res = await this.call('GET', `/v1/tasks${query}`, undefined, () => execApiCli(this.workspaceRoot, args, { bin: this.bin }));
    return res?.tasks || [];
  }

  getTask(id) {
    return this.call('GET', `/v1/tasks/${encodeURIComponent(id)}`, undefined, () => execApiCli(this.workspaceRoot, ['get', id], { bin: this.bin }));
  }

  getReceipt(id) {
    return this.call('GET', `/v1/tasks/${encodeURIComponent(id)}/receipt`, undefined, () => execApiCli(this.workspaceRoot, ['receipt', id], { bin: this.bin }));
  }

  getProgress(id, tail = 200) {
    return this.call(
      'GET',
      `/v1/tasks/${encodeURIComponent(id)}/progress?tail=${encodeURIComponent(String(tail))}`,
      undefined,
      () => execApiCli(this.workspaceRoot, ['progress', '--tail', String(tail), id], { bin: this.bin }),
    );
  }

  submitTask(payload) {
    return this.call('POST', '/v1/tasks', payload, () => {
      const args = ['submit'];
      if (payload.id) args.push('--id', payload.id);
      if (payload.project) args.push('--project', payload.project);
      if (payload.goal) args.push('--goal', payload.goal);
      if (payload.engine) args.push('--engine', payload.engine);
      if (payload.model) args.push('--model', payload.model);
      if (payload.plugin) args.push('--plugin', payload.plugin);
      return execApiCli(this.workspaceRoot, args, { bin: this.bin, input: payload.text || '' });
    });
  }

  submitReply(id, text, { expectedVersion } = {}) {
    return this.call(
      'POST',
      `/v1/tasks/${encodeURIComponent(id)}/replies`,
      { text, expected_version: expectedVersion || '' },
      () => {
        const args = ['reply', id];
        if (expectedVersion) args.push('--expected-version', expectedVersion);
        return execApiCli(this.workspaceRoot, args, { bin: this.bin, input: text });
      },
    );
  }

  performAction(id, action, { expectedVersion } = {}) {
    return this.call(
      'POST',
      `/v1/tasks/${encodeURIComponent(id)}/actions`,
      { action, expected_version: expectedVersion || '' },
      () => {
        const args = ['action', id];
        if (expectedVersion) args.push('--expected-version', expectedVersion);
        args.push(action);
        return execApiCli(this.workspaceRoot, args, { bin: this.bin });
      },
    );
  }

  createAttachment(taskIdOrNew, { name, bytes, sourcePath }) {
    const target = !taskIdOrNew || taskIdOrNew === 'new' ? 'new' : taskIdOrNew;
    const apiPath = target === 'new' ? '/v1/attachments' : `/v1/tasks/${encodeURIComponent(target)}/attachments`;
    const body = { name };
    if (sourcePath) body.source_path = sourcePath;
    else body.content_base64 = Buffer.from(bytes || []).toString('base64');
    return this.call('POST', apiPath, body, () => {
      const args = ['attach', '--task', target];
      if (name) args.push('--name', name);
      if (sourcePath) args.push('--file', sourcePath);
      return execApiCli(this.workspaceRoot, args, { bin: this.bin, input: sourcePath ? undefined : Buffer.from(bytes || []) });
    });
  }

  resolveLink(href, source = '') {
    return this.call(
      'POST',
      '/v1/links/resolve',
      { href, source },
      () => execApiCli(this.workspaceRoot, ['resolve-link', '--href', href, '--source', source], { bin: this.bin }),
    );
  }

  async search(query, project = '') {
    const params = new URLSearchParams({ q: query });
    if (project) params.set('project', project);
    const args = ['search'];
    if (project) args.push('--project', project);
    args.push(query);
    const res = await this.call('GET', `/v1/search?${params.toString()}`, undefined, () => execApiCli(this.workspaceRoot, args, { bin: this.bin }));
    return res?.matches || [];
  }

  subscribeEvents(handlers) {
    const ep = this.endpoint();
    if (!ep) return null;
    return subscribeEvents(ep, handlers);
  }
}

module.exports = { InboxClient };
