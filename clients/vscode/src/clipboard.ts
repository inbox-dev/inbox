import { execFile } from 'node:child_process';
import { fileURLToPath, pathToFileURL } from 'node:url';

export type ClipboardSnapshot =
  | { kind: 'files'; resources: string }
  | { kind: 'text'; text: string }
  | { kind: 'image'; format: 'png' | 'tiff' }
  | { kind: 'empty' };

const MACOS_CLIPBOARD_SCRIPT = String.raw`
ObjC.import('AppKit');

function run(argv) {
  function filePathURL(value) {
    const url = $.NSURL.URLWithString($(value));
    if (url.isNil() || !url.isFileURL) throw new Error('invalid-file-url');
    if (!url.isFileReferenceURL) return value;
    const resolved = url.filePathURL;
    if (resolved.isNil()) throw new Error('file-reference-unavailable');
    return ObjC.unwrap(resolved.absoluteString);
  }
  const board = $.NSPasteboard.generalPasteboard;
  const resources = board.dataForType($('code/file-list'));
  if (!resources.isNil()) {
    const value = $.NSString.alloc.initWithDataEncoding(resources, $.NSUTF8StringEncoding);
    if (!value.isNil() && ObjC.unwrap(value).trim()) {
      return JSON.stringify({
        kind: 'files',
        resources: ObjC.unwrap(value).split(/\r?\n/).filter(Boolean).map(filePathURL).join('\n'),
      });
    }
  }

  // Finder writes one file URL per pasteboard item, including multi-selection.
  const items = board.pasteboardItems;
  const files = [];
  if (!items.isNil()) {
    for (let i = 0; i < Number(items.count); i++) {
      const url = items.objectAtIndex(i).stringForType($.NSPasteboardTypeFileURL);
      if (!url.isNil()) files.push(filePathURL(ObjC.unwrap(url)));
    }
  }
  if (files.length) return JSON.stringify({ kind: 'files', resources: files.join('\n') });

  // Files may also have a text representation. Resolve them first, while
  // preserving text-over-image behavior for ordinary copying.
  const text = board.stringForType($.NSPasteboardTypeString);
  if (!text.isNil() && ObjC.unwrap(text)) return JSON.stringify({ kind: 'text', text: ObjC.unwrap(text) });

  const png = board.dataForType($.NSPasteboardTypePNG);
  if (!png.isNil()) {
    if (!png.writeToFileAtomically($(argv[0]), true)) throw new Error('image-write-failed');
    return JSON.stringify({ kind: 'image', format: 'png' });
  }

  const tiff = board.dataForType($.NSPasteboardTypeTIFF);
  if (!tiff.isNil()) {
    const bitmap = $.NSBitmapImageRep.alloc.initWithData(tiff);
    if (bitmap.isNil()) throw new Error('image-conversion-failed');
    const converted = bitmap.representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $.NSDictionary.dictionary);
    if (converted.isNil()) throw new Error('image-conversion-failed');
    if (!converted.writeToFileAtomically($(argv[0]), true)) throw new Error('image-write-failed');
    return JSON.stringify({ kind: 'image', format: 'tiff' });
  }

  return JSON.stringify({ kind: 'empty' });
}
`;

export interface ReadClipboardOptions {
  executor?: typeof execFile;
  timeoutMs?: number;
}

export function readClipboard(
  dest: string,
  { executor = execFile, timeoutMs = 3000 }: ReadClipboardOptions = {},
): Promise<ClipboardSnapshot> {
  if (typeof dest !== 'string' || !dest) {
    return Promise.reject(new TypeError('Clipboard image destination is required'));
  }
  return new Promise((resolve, reject) => {
    executor(
      'osascript',
      ['-l', 'JavaScript', '-e', MACOS_CLIPBOARD_SCRIPT, '--', dest],
      { encoding: 'utf8', timeout: timeoutMs, maxBuffer: 16 * 1024 * 1024 },
      (error, stdout) => {
        if (error) {
          const reason = error.killed ? 'timeout' : 'read-failed';
          reject(new Error(`Clipboard ${reason}`, { cause: error }));
          return;
        }
        try {
          const result = JSON.parse(String(stdout).trim()) as Partial<ClipboardSnapshot>;
          if (result.kind === 'files' && typeof result.resources === 'string') {
            resolve({ kind: 'files', resources: result.resources });
          } else if (result.kind === 'text' && typeof result.text === 'string') {
            resolve({ kind: 'text', text: result.text });
          } else if (result.kind === 'image' && (result.format === 'png' || result.format === 'tiff')) {
            resolve({ kind: 'image', format: result.format });
          } else if (result.kind === 'empty') {
            resolve({ kind: 'empty' });
          } else {
            reject(new Error('Clipboard result invalid'));
          }
        } catch (parseError) {
          reject(new Error('Clipboard result invalid', { cause: parseError }));
        }
      },
    );
  });
}

export function fileResourcesToMarkdownLinks(resources: string): string {
  if (typeof resources !== 'string' || !resources.trim()) {
    throw new Error('Clipboard file resources are empty');
  }
  const files = resources
    .split(/\r?\n/)
    .filter(Boolean)
    .map((value) => {
      try {
        const url = new URL(value);
        if (url.protocol !== 'file:') throw new Error('unsupported scheme');
        const file = fileURLToPath(url);
        if (file.startsWith('/.file/id=')) throw new Error('unresolved file reference');
        return file;
      } catch (error) {
        throw new Error('Clipboard file resource is invalid', { cause: error });
      }
    });
  if (!files.length) throw new Error('Clipboard file resources are empty');
  return files
    .map((file) => {
      const name = file
        .replace(/([\\`*_[\]<>])/g, '\\$1')
        .replace(/\r/g, '\\r')
        .replace(/\n/g, '\\n');
      const address = pathToFileURL(file)
        .href.replace('file://', 'vscode://file')
        .replace(/\(/g, '%28')
        .replace(/\)/g, '%29');
      return `[${name}](${address})`;
    })
    .join('\n');
}
