import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  type AttachmentContext,
  type AttachmentResult,
  createAttachment,
  real,
  type TaskRecord,
  type TaskStore,
  type WorkspaceRef,
} from '../../sdk/src/index.ts';
import { type ClipboardSnapshot, fileResourcesToMarkdownLinks, readClipboard } from './clipboard.ts';
import { label } from './labels.ts';
import type {
  VsCodeApi,
  VsDataTransfer,
  VsDocumentPasteEdit,
  VsTabInput,
  VsTextDocument,
  VsUri,
} from './vscode-types.ts';

export const VISUAL_EDITOR_ID = 'vscode.markdown.editor';

const IMAGE_TYPES = new Map<string, string>([
  ['image/png', 'png'],
  ['image/jpeg', 'jpg'],
  ['image/gif', 'gif'],
  ['image/webp', 'webp'],
]);

export type PasteTargetContext = TaskRecord | { workspace: WorkspaceRef; dir?: undefined };

export function pasteContext(file: string | undefined, store: TaskStore): PasteTargetContext | undefined {
  if (!file) return undefined;
  const workspace = store.workspaceFor(file);
  if (!workspace) return undefined;
  const physical = real(file) || path.resolve(file);
  if (
    physical === path.join(workspace.root, 'new.md') ||
    physical === path.join(workspace.root, 'compose.md')
  ) {
    return { workspace };
  }
  let task = store.getTask(physical);
  if (!task) {
    store.refresh();
    task = store.getTask(physical);
  }
  if (task && physical === task.receipt) return task;
  return undefined;
}

export function attachmentMarkdownForDocument(
  file: string,
  context: PasteTargetContext,
  attachment: AttachmentResult,
): string {
  const sourceDir = context.dir || context.workspace.root;
  const docDir = path.dirname(path.resolve(file));
  if (docDir === sourceDir) return attachment.markdown;
  const relative = encodeURI(path.relative(docDir, attachment.path).split(path.sep).join('/'));
  const open = attachment.markdown.lastIndexOf('](');
  if (open < 0) return attachment.markdown;
  return `${attachment.markdown.slice(0, open + 2)}${relative})`;
}

export function localPaths(value: string): string[] {
  const files: string[] = [];
  for (const line of value.split(/\r?\n/)) {
    if (!line || line.startsWith('#')) continue;
    try {
      const url = new URL(line);
      if (url.protocol === 'file:' && (!url.hostname || url.hostname === 'localhost')) {
        files.push(fileURLToPath(url));
      }
    } catch {
      /* Ignore non-local URI entries. */
    }
  }
  return files;
}

export function createPasteProvider(
  vscode: VsCodeApi,
  store: TaskStore,
  language: () => string,
  threshold: () => number,
) {
  const kind = vscode.DocumentDropOrPasteEditKind.Empty
    ? vscode.DocumentDropOrPasteEditKind.Empty.append('inbox', 'attachment')
    : new vscode.DocumentDropOrPasteEditKind('inbox.attachment');
  const title = () => label(language(), 'pasteAttachment');
  return {
    kind,
    async provideDocumentPasteEdits(
      document: VsTextDocument,
      _ranges: unknown[],
      dataTransfer: VsDataTransfer,
    ): Promise<VsDocumentPasteEdit[] | undefined> {
      if (document.uri.scheme !== 'file') return undefined;
      const context = pasteContext(document.uri.fsPath, store);
      if (!context) return undefined;

      const uris = dataTransfer.get('text/uri-list');
      if (uris) {
        const files = localPaths(await uris.asString()).filter((file) => {
          try {
            return fs.statSync(file).isFile();
          } catch {
            return false;
          }
        });
        if (files.length) {
          const edit = new vscode.DocumentPasteEdit('', title(), kind);
          edit.inboxFiles = { context, files, documentPath: document.uri.fsPath };
          return [edit];
        }
      }

      for (const [mime, extension] of IMAGE_TYPES) {
        const file = dataTransfer.get(mime)?.asFile();
        if (file) {
          const bytes = Buffer.from(await file.data());
          const edit = new vscode.DocumentPasteEdit('', title(), kind);
          edit.inboxAttachment = {
            context,
            bytes,
            name: file.name || `image.${extension}`,
            documentPath: document.uri.fsPath,
          };
          return [edit];
        }
      }

      const plain = dataTransfer.get('text/plain');
      if (!plain) return undefined;
      const value = await plain.asString();
      if ([...value].length <= threshold()) return undefined;
      const edit = new vscode.DocumentPasteEdit('', title(), kind);
      edit.inboxAttachment = {
        context,
        bytes: Buffer.from(value, 'utf8'),
        name: 'pasted-text.txt',
        documentPath: document.uri.fsPath,
      };
      return [edit];
    },
    resolveDocumentPasteEdit(edit: VsDocumentPasteEdit): VsDocumentPasteEdit {
      if (edit.inboxAttachment) {
        const { context, bytes, name, documentPath } = edit.inboxAttachment;
        const target = context as PasteTargetContext;
        const created = createAttachment(target as AttachmentContext, bytes, name);
        edit.insertText = attachmentMarkdownForDocument(documentPath, target, created);
        edit.inboxAttachment = undefined;
      } else if (edit.inboxFiles) {
        const { context, files, documentPath } = edit.inboxFiles;
        const target = context as PasteTargetContext;
        edit.insertText = files
          .map((file) =>
            attachmentMarkdownForDocument(
              documentPath,
              target,
              createAttachment(target as AttachmentContext, fs.readFileSync(file), path.basename(file)),
            ),
          )
          .join('\n');
        edit.inboxFiles = undefined;
      }
      return edit;
    },
  };
}

export interface VisualPasteOptions {
  readClipboard?: (dest: string) => Promise<ClipboardSnapshot>;
}

export interface PasteRequest {
  nativeFallback?: boolean;
  attachmentsOnly?: boolean;
  file?: string;
  version?: number;
}

export function createVisualPaste(
  vscode: VsCodeApi,
  store: TaskStore,
  _language: () => string,
  threshold: () => number,
  options: VisualPasteOptions = {},
) {
  const read: (dest: string) => Promise<ClipboardSnapshot> =
    options.readClipboard ||
    (process.platform === 'darwin'
      ? (dest) => readClipboard(dest)
      : async () => {
          const text = await vscode.env.clipboard?.readText?.();
          return text ? { kind: 'text', text } : { kind: 'empty' };
        });

  const isSupportedTabInput = (input: VsTabInput | undefined): boolean => {
    if (!input) return false;
    if (typeof vscode.TabInputText === 'function' && input instanceof vscode.TabInputText) return true;
    if (typeof vscode.TabInputCustom === 'function' && input instanceof vscode.TabInputCustom) {
      return input.viewType === VISUAL_EDITOR_ID;
    }
    return input.viewType === VISUAL_EDITOR_ID || input.viewType === undefined;
  };

  const isCustomEditorInput = (input: VsTabInput | undefined): boolean =>
    (typeof vscode.TabInputCustom === 'function' && input instanceof vscode.TabInputCustom) ||
    input?.viewType === VISUAL_EDITOR_ID;

  const resolveActiveTarget = () => {
    const tab = vscode.window.tabGroups?.activeTabGroup?.activeTab;
    const input = tab?.input;
    const uri = input?.uri || vscode.window.activeTextEditor?.document?.uri;
    return { tab, input, uri };
  };

  const insertIntoDocument = async (
    uri: VsUri,
    value: string,
    active: () => boolean,
    customEditor: boolean,
  ): Promise<boolean> => {
    if (!customEditor) {
      const editor = vscode.window.activeTextEditor;
      if (editor?.document?.uri?.fsPath === uri.fsPath && editor.selection) {
        if (!active()) return false;
        const edit = new vscode.WorkspaceEdit();
        edit.replace(uri, editor.selection, value);
        if (!(await vscode.workspace.applyEdit(edit))) throw new Error('Paste insertion rejected');
        return true;
      }
    }
    const doc = await vscode.workspace.openTextDocument(uri);
    if (!active()) return false;
    const text = doc.getText();
    const edit = new vscode.WorkspaceEdit();
    edit.insert(uri, doc.positionAt(text.length), `${text.endsWith('\n') ? '\n' : '\n\n'}${value}\n`);
    if (!(await vscode.workspace.applyEdit(edit))) throw new Error('Paste insertion rejected');
    return true;
  };

  const paste = async ({
    nativeFallback = false,
    attachmentsOnly = false,
    file,
    version,
  }: PasteRequest = {}): Promise<unknown> => {
    const { tab, input, uri } = resolveActiveTarget();
    if (attachmentsOnly && file && file !== uri?.fsPath) return false;
    const customEditor = isCustomEditorInput(input);
    let document: VsTextDocument | undefined;
    const active = () => {
      if (document && version !== undefined && document.version !== version) return false;
      if (!tab) return vscode.window.activeTextEditor?.document?.uri?.fsPath === uri?.fsPath;
      const current = vscode.window.tabGroups?.activeTabGroup?.activeTab;
      return (
        current === tab &&
        current?.input?.uri?.fsPath === uri?.fsPath &&
        current?.input?.constructor === input?.constructor &&
        current?.input?.viewType === input?.viewType
      );
    };

    const context = uri?.scheme === 'file' ? pasteContext(uri.fsPath, store) : undefined;
    if (uri?.scheme !== 'file' || !context || (input && !isSupportedTabInput(input))) {
      if (attachmentsOnly) return false;
      if (nativeFallback && typeof vscode.commands?.executeCommand === 'function') {
        return vscode.commands.executeCommand('editor.action.clipboardPasteAction');
      }
      return false;
    }

    if (attachmentsOnly && version !== undefined) {
      document = await vscode.workspace.openTextDocument(uri);
      if (!active()) return false;
    }

    const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'inbox-paste-'));
    try {
      let snapshot: ClipboardSnapshot;
      try {
        snapshot = await read(path.join(temporary, 'image.png'));
      } catch (error) {
        if (attachmentsOnly) return false;
        if (!nativeFallback) throw error;
        if (active() && typeof vscode.commands?.executeCommand === 'function') {
          return vscode.commands.executeCommand('editor.action.clipboardPasteAction');
        }
        return false;
      }

      if (!active()) return false;

      if (snapshot.kind === 'files') {
        const links = fileResourcesToMarkdownLinks(snapshot.resources);
        return await insertIntoDocument(uri, links, active, customEditor);
      }

      if (snapshot.kind === 'image') {
        const bytes = fs.readFileSync(path.join(temporary, 'image.png'));
        const created = createAttachment(context as AttachmentContext, bytes, 'image.png');
        try {
          const markdown = attachmentMarkdownForDocument(uri.fsPath, context, created);
          const inserted = await insertIntoDocument(uri, markdown, active, customEditor);
          if (!inserted) fs.rmSync(created.path, { force: true });
          return inserted;
        } catch (error) {
          fs.rmSync(created.path, { force: true });
          throw error;
        }
      }

      if (snapshot.kind === 'text') {
        const text = snapshot.text;
        if (!text) return false;
        if ([...text].length > threshold()) {
          const created = createAttachment(
            context as AttachmentContext,
            Buffer.from(text, 'utf8'),
            'pasted-text.txt',
          );
          try {
            const markdown = attachmentMarkdownForDocument(uri.fsPath, context, created);
            const inserted = await insertIntoDocument(uri, markdown, active, customEditor);
            if (!inserted) fs.rmSync(created.path, { force: true });
            return inserted;
          } catch (error) {
            fs.rmSync(created.path, { force: true });
            throw error;
          }
        }
        if (attachmentsOnly) return false;
        if (nativeFallback || !customEditor) {
          if (typeof vscode.commands?.executeCommand === 'function') {
            return vscode.commands.executeCommand('editor.action.clipboardPasteAction');
          }
          return false;
        }
        return await insertIntoDocument(uri, text, active, customEditor);
      }

      if (attachmentsOnly) return false;
      if (nativeFallback && typeof vscode.commands?.executeCommand === 'function') {
        return vscode.commands.executeCommand('editor.action.clipboardPasteAction');
      }
      return false;
    } finally {
      fs.rmSync(temporary, { recursive: true, force: true });
    }
  };

  return { paste };
}
