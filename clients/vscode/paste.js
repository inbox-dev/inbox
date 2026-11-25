'use strict';

const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { fileURLToPath } = require('node:url');
const core = require('../sdk');
const { real } = require('../sdk/files');
const { label } = require('./labels');
const { readClipboard, fileResourcesToMarkdownLinks } = require('./clipboard');

const VISUAL_EDITOR_ID = 'vscode.markdown.editor';
const IMAGE_TYPES = new Map([
  ['image/png', 'png'], ['image/jpeg', 'jpg'], ['image/gif', 'gif'], ['image/webp', 'webp'],
]);

function pasteContext(file, store) {
  if (!file) return;
  const workspace = store.workspaceFor(file);
  if (!workspace) return;
  const physical = real(file) || path.resolve(file);
  if (physical === path.join(workspace.root, 'new.md') || physical === path.join(workspace.root, 'compose.md')) {
    return { workspace };
  }
  let task = store.getTask(physical);
  if (!task) {
    store.refresh();
    task = store.getTask(physical);
  }
  if (task && physical === task.receipt) return task;
}

function attachmentMarkdownForDocument(file, context, attachment) {
  const sourceDir = context.dir || (context.workspace || context).root;
  const docDir = path.dirname(path.resolve(file));
  if (docDir === sourceDir) return attachment.markdown;
  const relative = encodeURI(path.relative(docDir, attachment.path).split(path.sep).join('/'));
  const open = attachment.markdown.lastIndexOf('](');
  if (open < 0) return attachment.markdown;
  return `${attachment.markdown.slice(0, open + 2)}${relative})`;
}

function localPaths(value) {
  const files = [];
  for (const line of value.split(/\r?\n/)) {
    if (!line || line.startsWith('#')) continue;
    try {
      const url = new URL(line);
      if (url.protocol === 'file:' && (!url.hostname || url.hostname === 'localhost')) files.push(fileURLToPath(url));
    } catch { /* Ignore non-local URI entries. */ }
  }
  return files;
}

function createPasteProvider(vscode, store, language, threshold) {
  const kind = vscode.DocumentDropOrPasteEditKind.Empty
    ? vscode.DocumentDropOrPasteEditKind.Empty.append('inbox', 'attachment')
    : new vscode.DocumentDropOrPasteEditKind('inbox.attachment');
  const title = () => label(language(), 'pasteAttachment');
  return {
    kind,
    async provideDocumentPasteEdits(document, ranges, dataTransfer) {
      if (document.uri.scheme !== 'file') return;
      const context = pasteContext(document.uri.fsPath, store);
      if (!context) return;

      const uris = dataTransfer.get('text/uri-list');
      if (uris) {
        const files = localPaths(await uris.asString()).filter(file => {
          try { return fs.statSync(file).isFile(); } catch { return false; }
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
          edit.inboxAttachment = { context, bytes, name: file.name || `image.${extension}`, documentPath: document.uri.fsPath };
          return [edit];
        }
      }

      const plain = dataTransfer.get('text/plain');
      if (!plain) return;
      const value = await plain.asString();
      if ([...value].length <= threshold()) return;
      const edit = new vscode.DocumentPasteEdit('', title(), kind);
      edit.inboxAttachment = { context, bytes: Buffer.from(value, 'utf8'), name: 'pasted-text.txt', documentPath: document.uri.fsPath };
      return [edit];
    },
    resolveDocumentPasteEdit(edit) {
      if (edit.inboxAttachment) {
        const { context, bytes, name, documentPath } = edit.inboxAttachment;
        const created = core.createAttachment(context, bytes, name);
        edit.insertText = attachmentMarkdownForDocument(documentPath, context, created);
        delete edit.inboxAttachment;
      } else if (edit.inboxFiles) {
        const { context, files, documentPath } = edit.inboxFiles;
        edit.insertText = files
          .map(file => attachmentMarkdownForDocument(documentPath, context, core.createAttachment(context, fs.readFileSync(file), path.basename(file))))
          .join('\n');
        delete edit.inboxFiles;
      }
      return edit;
    },
  };
}

function createVisualPaste(vscode, store, language, threshold, options = {}) {
  const read = options.readClipboard || (
    process.platform === 'darwin'
      ? readClipboard
      : async () => {
        const text = await vscode.env.clipboard?.readText?.();
        return text ? { kind: 'text', text } : { kind: 'empty' };
      }
  );

  const isSupportedTabInput = input => {
    if (!input) return false;
    if (typeof vscode.TabInputText === 'function' && input instanceof vscode.TabInputText) return true;
    if (typeof vscode.TabInputCustom === 'function' && input instanceof vscode.TabInputCustom) {
      return input.viewType === VISUAL_EDITOR_ID;
    }
    return input.viewType === VISUAL_EDITOR_ID || input.viewType === undefined;
  };

  const isCustomEditorInput = input => (
    (typeof vscode.TabInputCustom === 'function' && input instanceof vscode.TabInputCustom)
    || input?.viewType === VISUAL_EDITOR_ID
  );

  const resolveActiveTarget = () => {
    const tab = vscode.window.tabGroups?.activeTabGroup?.activeTab;
    const input = tab?.input;
    const uri = input?.uri || vscode.window.activeTextEditor?.document?.uri;
    return { tab, input, uri };
  };

  const insertIntoDocument = async (uri, value, active, customEditor) => {
    if (!customEditor) {
      const editor = vscode.window.activeTextEditor;
      if (editor?.document?.uri?.fsPath === uri.fsPath && editor.selection) {
        if (!active()) return false;
        const edit = new vscode.WorkspaceEdit();
        edit.replace(uri, editor.selection, value);
        if (!await vscode.workspace.applyEdit(edit)) throw new Error('Paste insertion rejected');
        return true;
      }
    }
    const doc = await vscode.workspace.openTextDocument(uri);
    if (!active()) return false;
    const text = doc.getText();
    const edit = new vscode.WorkspaceEdit();
    edit.insert(uri, doc.positionAt(text.length), `${text.endsWith('\n') ? '\n' : '\n\n'}${value}\n`);
    if (!await vscode.workspace.applyEdit(edit)) throw new Error('Paste insertion rejected');
    return true;
  };

  const paste = async ({ nativeFallback = false, attachmentsOnly = false, file, version } = {}) => {
    const { tab, input, uri } = resolveActiveTarget();
    if (attachmentsOnly && file && file !== uri?.fsPath) return false;
    const customEditor = isCustomEditorInput(input);
    let document;
    const active = () => {
      if (document && version !== undefined && document.version !== version) return false;
      if (!tab) return vscode.window.activeTextEditor?.document?.uri?.fsPath === uri?.fsPath;
      const current = vscode.window.tabGroups?.activeTabGroup?.activeTab;
      return current === tab
        && current?.input?.uri?.fsPath === uri?.fsPath
        && current?.input?.constructor === input?.constructor
        && current?.input?.viewType === input?.viewType;
    };

    const context = uri?.scheme === 'file' ? pasteContext(uri.fsPath, store) : undefined;
    if (!uri || uri.scheme !== 'file' || !context || (input && !isSupportedTabInput(input))) {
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
      let snapshot;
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
        const created = core.createAttachment(context, bytes, 'image.png');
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
          const created = core.createAttachment(context, Buffer.from(text, 'utf8'), 'pasted-text.txt');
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

module.exports = {
  VISUAL_EDITOR_ID,
  createPasteProvider,
  createVisualPaste,
  attachmentMarkdownForDocument,
  localPaths,
  pasteContext,
};
