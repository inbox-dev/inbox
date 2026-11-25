'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { fileURLToPath } = require('node:url');
const core = require('../sdk');
const { real } = require('../sdk/files');
const { label } = require('./labels');

const IMAGE_TYPES = new Map([
  ['image/png', 'png'], ['image/jpeg', 'jpg'], ['image/gif', 'gif'], ['image/webp', 'webp'],
]);

function pasteContext(file, store) {
  const workspace = store.workspaceFor(file);
  if (!workspace) return;
  const physical = real(file) || path.resolve(file);
  if (physical === path.join(workspace.root, 'new.md')) return { workspace };
  let task = store.getTask(physical);
  if (!task) {
    store.refresh();
    task = store.getTask(physical);
  }
  if (task && physical === task.receipt) return task;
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
          edit.inboxFiles = { context, files };
          return [edit];
        }
      }

      for (const [mime, extension] of IMAGE_TYPES) {
        const file = dataTransfer.get(mime)?.asFile();
        if (file) {
          const bytes = Buffer.from(await file.data());
          const edit = new vscode.DocumentPasteEdit('', title(), kind);
          edit.inboxAttachment = { context, bytes, name: file.name || `image.${extension}` };
          return [edit];
        }
      }

      const plain = dataTransfer.get('text/plain');
      if (!plain) return;
      const value = await plain.asString();
      if ([...value].length <= threshold()) return;
      const edit = new vscode.DocumentPasteEdit('', title(), kind);
      edit.inboxAttachment = { context, bytes: Buffer.from(value, 'utf8'), name: 'pasted-text.txt' };
      return [edit];
    },
    resolveDocumentPasteEdit(edit) {
      if (edit.inboxAttachment) {
        const { context, bytes, name } = edit.inboxAttachment;
        edit.insertText = core.createAttachment(context, bytes, name).markdown;
        delete edit.inboxAttachment;
      } else if (edit.inboxFiles) {
        const { context, files } = edit.inboxFiles;
        edit.insertText = files.map(file => core.createAttachment(context, fs.readFileSync(file), path.basename(file)).markdown).join('\n');
        delete edit.inboxFiles;
      }
      return edit;
    },
  };
}

module.exports = { createPasteProvider, localPaths, pasteContext };
