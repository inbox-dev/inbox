import path from 'node:path';
import { findVisibleTaskPath, parseLink, type TaskLookupStore } from '../../sdk/src/index.ts';
import { label } from './labels.ts';
import type { VsCodeApi, VsDocumentLink, VsTextDocument, VsUri } from './vscode-types.ts';

function normalizeHref(href: string): string {
  if (/^vscode:\/\/file\//i.test(href)) return `file:///${href.slice('vscode://file/'.length)}`;
  return href;
}

/**
 * Runtime logs inside `.inbox/tasks/<id>/.run/` open via virtual read-only URI
 * schemes so VS Code Explorer never auto-reveals the hidden `.inbox/` tree.
 */
export function virtualUriForTarget(vscode: VsCodeApi, target: string): VsUri | undefined {
  const normalized = target.split(path.sep).join('/');
  if (/\/\.inbox\/tasks\/[^/]+\/\.run\/progress\.log$/i.test(normalized)) {
    return vscode.Uri.from({ scheme: 'inbox-progress', path: target });
  }
  if (/\/\.inbox\/tasks\/[^/]+\/\.run\/chat\.md$/i.test(normalized)) {
    return vscode.Uri.from({ scheme: 'inbox-view', path: target });
  }
  return undefined;
}

export interface OpenLinkInput {
  href: string;
  source: string;
}

export function createLinkProvider(vscode: VsCodeApi, store: TaskLookupStore, language: () => string) {
  return {
    provideDocumentLinks(document: VsTextDocument): VsDocumentLink[] {
      if (document.uri.scheme !== 'file' || !store.workspaceFor?.(document.uri.fsPath)) return [];
      const text = document.getText();
      const links: VsDocumentLink[] = [];
      const markdownLink = /!?\[[^\]\n]*\]\((<[^>\n]+>|[^\s)]+)(?:\s+"[^"]*")?\)/g;
      let match = markdownLink.exec(text);
      while (match) {
        const raw = match[1] ?? '';
        const href = raw.startsWith('<') ? raw.slice(1, -1) : raw;
        if (
          href &&
          !href.startsWith('#') &&
          !/^https?:\/\//i.test(href) &&
          (!/^[a-z][a-z\d+.-]*:/i.test(href) || /^(?:file:|vscode:\/\/file\/)/i.test(href))
        ) {
          const openParen = match[0].indexOf('](') + 2;
          const offset = match[0].indexOf(raw, openParen);
          const start = document.positionAt(match.index + offset);
          const end = document.positionAt(match.index + offset + raw.length);
          const args = [{ href, source: document.uri.fsPath }];
          const target = vscode.Uri.parse(
            `command:inbox.openLinkBeside?${encodeURIComponent(JSON.stringify(args))}`,
          );
          const link = new vscode.DocumentLink(new vscode.Range(start, end), target);
          link.tooltip = label(language(), 'openLinkBeside');
          links.push(link);
        }
        match = markdownLink.exec(text);
      }
      return links;
    },
  };
}

export interface OpenLinkExternalHandler {
  shouldHandle(filePath: string): boolean;
  handle(uri: VsUri): Promise<unknown> | unknown;
}

export interface OpenLinkBindingRecorder {
  recordExplicitOpen(uri: VsUri, taskId: string): void;
}

export interface OpenLinkBesideOptions {
  external?: OpenLinkExternalHandler;
  binding?: OpenLinkBindingRecorder;
  preferDefaultOpen?: boolean;
  preserveFocus?: boolean;
}

export async function openLinkBeside(
  vscode: VsCodeApi,
  store: TaskLookupStore,
  input: OpenLinkInput | undefined,
  externalOrOptions?: OpenLinkExternalHandler | OpenLinkBesideOptions,
): Promise<unknown> {
  if (!input || typeof input.href !== 'string' || typeof input.source !== 'string') return;
  if (!store.workspaceFor?.(input.source)) return;
  const opts: OpenLinkBesideOptions =
    externalOrOptions && 'shouldHandle' in externalOrOptions
      ? { external: externalOrOptions }
      : externalOrOptions || {};
  const external = opts.external;
  const link = parseLink(normalizeHref(input.href), input.source, store);
  if (link.kind === 'web') return vscode.env.openExternal(vscode.Uri.parse(link.target));
  if (link.kind === 'task') {
    const visible = link.task ? findVisibleTaskPath(link.task) : '';
    const targetPath = visible || link.target;
    const options = { viewColumn: vscode.ViewColumn.One, preview: false };
    if (typeof vscode.commands?.executeCommand === 'function') {
      return vscode.commands.executeCommand('vscode.open', vscode.Uri.file(targetPath), options);
    }
    return vscode.window.showTextDocument(vscode.Uri.file(targetPath), options);
  }
  const line = link.line ? Math.max(0, link.line - 1) : 0;
  const column = link.column ? Math.max(0, link.column - 1) : 0;
  const endLine = link.endLine ? Math.max(line, link.endLine - 1) : line;
  const endColumn = endLine === line ? column : 0;
  const selection = link.line ? new vscode.Range(line, column, endLine, endColumn) : undefined;
  const virtualUri = virtualUriForTarget(vscode, link.target);
  if (!virtualUri && !selection && external?.shouldHandle(link.target)) {
    return external.handle(vscode.Uri.file(link.target));
  }
  const uri = virtualUri ?? vscode.Uri.file(link.target);
  const sourceTask = store.getTask(input.source);
  if (sourceTask) {
    opts.binding?.recordExplicitOpen(uri, sourceTask.id);
  }
  const preserveFocus = opts.preserveFocus ?? true;
  const options: Record<string, unknown> = {
    viewColumn: vscode.ViewColumn.Two || vscode.ViewColumn.Beside,
    preserveFocus,
    preview: true,
  };
  if (selection) options.selection = selection;
  if (
    opts.preferDefaultOpen &&
    !virtualUri &&
    !selection &&
    typeof vscode.commands?.executeCommand === 'function'
  ) {
    return vscode.commands.executeCommand('vscode.open', uri, options);
  }
  const editor = await vscode.window.showTextDocument(uri, options);
  if (selection && editor?.revealRange) editor.revealRange(selection, vscode.TextEditorRevealType.InCenter);
  return editor;
}
