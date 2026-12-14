import { execFile } from 'node:child_process';
import path from 'node:path';
import { label } from './labels.ts';
import type { VsCodeApi } from './vscode-types.ts';

export type ExternalOpenMode = 'open' | 'reveal' | 'ask' | 'off';

export const DEFAULT_EXTERNAL_OPEN_EXTENSIONS = [
  '.xlsx',
  '.xls',
  '.xlsm',
  '.xlsb',
  '.ods',
  '.docx',
  '.doc',
  '.odt',
  '.rtf',
  '.pptx',
  '.ppt',
  '.odp',
  '.numbers',
  '.pages',
  '.key',
  '.pdf',
  '.zip',
  '.tar',
  '.gz',
  '.tgz',
  '.7z',
  '.rar',
  '.dmg',
  '.pkg',
  '.mp4',
  '.mov',
  '.mkv',
  '.avi',
  '.mp3',
  '.wav',
  '.m4a',
] as const;

const VALID_MODES = new Set<ExternalOpenMode>(['open', 'reveal', 'ask', 'off']);

const MACOS_COPY_FILE_SCRIPT = `
ObjC.import('AppKit');

function run(argv) {
  const filePath = argv[0];
  if (!filePath) throw new Error('missing-file-path');
  const url = $.NSURL.fileURLWithPath($(filePath));
  if (url.isNil()) throw new Error('invalid-file-path');
  const board = $.NSPasteboard.generalPasteboard;
  board.clearContents;
  if (!board.writeObjects($.NSArray.arrayWithObject(url))) {
    throw new Error('copy-file-failed');
  }
  return 'ok';
}
`;

export function normalizeExternalOpenMode(value: unknown): ExternalOpenMode {
  if (typeof value === 'string' && VALID_MODES.has(value as ExternalOpenMode)) {
    return value as ExternalOpenMode;
  }
  return 'open';
}

export function normalizeExternalExtensions(extensions: readonly string[] | undefined): Set<string> {
  const source = Array.isArray(extensions) ? extensions : DEFAULT_EXTERNAL_OPEN_EXTENSIONS;
  const set = new Set<string>();
  for (const item of source) {
    if (typeof item !== 'string') continue;
    const trimmed = item.trim().toLowerCase();
    if (!trimmed) continue;
    set.add(trimmed.startsWith('.') ? trimmed : `.${trimmed}`);
  }
  return set;
}

export function isExternalOpenFile(
  filePath: string | undefined,
  extensions: readonly string[] | ReadonlySet<string> = DEFAULT_EXTERNAL_OPEN_EXTENSIONS,
): boolean {
  if (typeof filePath !== 'string' || !filePath) return false;
  const ext = path.extname(filePath).toLowerCase();
  if (!ext) return false;
  const set = Array.isArray(extensions)
    ? normalizeExternalExtensions(extensions)
    : (extensions as ReadonlySet<string>);
  return set.has(ext);
}

export interface ExternalFileActions {
  openWithDefaultApp?: (filePath: string) => Promise<void>;
  copyFileToClipboard?: (filePath: string) => Promise<void>;
  platform?: NodeJS.Platform;
  executor?: typeof execFile;
}

function execFileAsync(
  executor: typeof execFile,
  command: string,
  args: string[],
  timeoutMs = 5000,
): Promise<void> {
  return new Promise((resolve, reject) => {
    executor(command, args, { encoding: 'utf8', timeout: timeoutMs }, (error) => {
      if (error) {
        reject(error);
        return;
      }
      resolve();
    });
  });
}

export async function openFileInOs(
  vscode: VsCodeApi,
  filePath: string,
  options: { platform?: NodeJS.Platform; executor?: typeof execFile } = {},
): Promise<void> {
  const platform = options.platform ?? process.platform;
  const executor = options.executor ?? execFile;
  if (platform === 'darwin') {
    try {
      await execFileAsync(executor, 'open', [filePath]);
      return;
    } catch {
      // Fall through to vscode.env.openExternal if spawning `open` fails.
    }
  } else if (platform === 'linux') {
    try {
      await execFileAsync(executor, 'xdg-open', [filePath]);
      return;
    } catch {
      // Fall through to vscode.env.openExternal if `xdg-open` is unavailable.
    }
  }
  const opened = await vscode.env.openExternal(vscode.Uri.file(filePath));
  if (opened === false) {
    throw new Error(`Unable to open file externally: ${filePath}`);
  }
}

export async function copyFileToOsClipboard(
  filePath: string,
  options: { platform?: NodeJS.Platform; executor?: typeof execFile } = {},
): Promise<void> {
  const platform = options.platform ?? process.platform;
  const executor = options.executor ?? execFile;
  if (platform !== 'darwin') {
    throw new Error('File clipboard copy is only supported on macOS');
  }
  await execFileAsync(executor, 'osascript', [
    '-l',
    'JavaScript',
    '-e',
    MACOS_COPY_FILE_SCRIPT,
    '--',
    filePath,
  ]);
}

export interface HandleExternalArtifactOptions {
  mode: ExternalOpenMode;
  language: () => string;
  actions?: ExternalFileActions;
  onError?: (error: unknown) => void;
}

export async function handleExternalArtifact(
  vscode: VsCodeApi,
  filePath: string,
  options: HandleExternalArtifactOptions,
): Promise<boolean> {
  const mode = normalizeExternalOpenMode(options.mode);
  if (mode === 'off') return false;

  const lang = options.language();
  const platform = options.actions?.platform ?? process.platform;
  const uri = vscode.Uri.file(filePath);
  const name = path.basename(filePath);
  const isMac = platform === 'darwin';

  const openDefault = async () => {
    if (options.actions?.openWithDefaultApp) {
      await options.actions.openWithDefaultApp(filePath);
      return;
    }
    await openFileInOs(vscode, filePath, { platform, executor: options.actions?.executor });
  };

  const revealInOs = async () => {
    if (typeof vscode.commands?.executeCommand === 'function') {
      await vscode.commands.executeCommand('revealFileInOS', uri);
      return;
    }
    await openDefault();
  };

  const copyFile = async () => {
    if (options.actions?.copyFileToClipboard) {
      await options.actions.copyFileToClipboard(filePath);
    } else {
      await copyFileToOsClipboard(filePath, { platform, executor: options.actions?.executor });
    }
    vscode.window.showInformationMessage(label(lang, 'externalCopiedFile'));
  };

  const copyPath = async () => {
    await vscode.env.clipboard?.writeText?.(filePath);
    vscode.window.showInformationMessage(label(lang, 'externalCopiedPath'));
  };

  const openBtn = label(lang, 'externalOpenDefault');
  const revealBtn = label(lang, isMac ? 'externalRevealFinder' : 'externalRevealFolder');
  const copyFileBtn = label(lang, 'externalCopyFile');
  const copyPathBtn = label(lang, 'externalCopyPath');

  const handleNoticeAction = async (picked: unknown) => {
    if (picked === openBtn) {
      await openDefault();
    } else if (picked === revealBtn) {
      await revealInOs();
    } else if (picked === copyFileBtn) {
      await copyFile();
    } else if (picked === copyPathBtn) {
      await copyPath();
    }
  };

  const showNotice = (message: string, buttons: string[]) => {
    Promise.resolve(vscode.window.showInformationMessage(message, ...buttons))
      .then((picked) => handleNoticeAction(picked))
      .catch((error) => {
        if (options.onError) {
          options.onError(error);
        } else {
          vscode.window.showErrorMessage(String(error instanceof Error ? error.message : error));
        }
      });
  };

  const secondaryButtons = isMac ? [copyFileBtn, copyPathBtn] : [copyPathBtn];

  if (mode === 'open') {
    await openDefault();
    const message = label(lang, 'externalOpenedMessage').replace('{name}', name);
    showNotice(message, [revealBtn, ...secondaryButtons]);
    return true;
  }

  if (mode === 'reveal') {
    await revealInOs();
    const message = label(
      lang,
      isMac ? 'externalRevealedFinderMessage' : 'externalRevealedFolderMessage',
    ).replace('{name}', name);
    showNotice(message, [openBtn, ...secondaryButtons]);
    return true;
  }

  // mode === 'ask'
  const message = label(lang, 'externalAskMessage').replace('{name}', name);
  showNotice(message, [openBtn, revealBtn, ...secondaryButtons]);
  return true;
}
