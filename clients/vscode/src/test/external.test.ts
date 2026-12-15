import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, expect, test } from 'vitest';
import { TaskStore } from '../../../sdk/src/index.ts';
import { activate } from '../extension.ts';
import {
  copyFileToOsClipboard,
  DEFAULT_EXTERNAL_OPEN_EXTENSIONS,
  handleExternalArtifact,
  isExternalOpenFile,
  normalizeExternalExtensions,
  openFileInOs,
} from '../external.ts';
import { createSplitLayout } from '../layout.ts';
import { createMockVscode, createWorkspaceFixture } from './mock-vscode.ts';

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});
const registerCleanup = (fn: () => void) => cleanups.push(fn);

const vscodeDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const flushMicrotasks = () => new Promise((resolve) => setImmediate(resolve));

class MockTabInputText {
  uri: any;
  constructor(uri: any) {
    this.uri = uri;
  }
}

class MockTabInputCustom {
  uri: any;
  viewType: string;
  constructor(uri: any, viewType: string) {
    this.uri = uri;
    this.viewType = viewType;
  }
}

test('package.json externalOpenExtensions default stays aligned with DEFAULT_EXTERNAL_OPEN_EXTENSIONS', () => {
  const pkg = JSON.parse(fs.readFileSync(path.join(vscodeDir, 'package.json'), 'utf8')) as any;
  expect(pkg.contributes.configuration.properties['inbox.externalOpenExtensions'].default).toEqual([
    ...DEFAULT_EXTERNAL_OPEN_EXTENSIONS,
  ]);
  expect(pkg.contributes.configuration.properties['inbox.externalOpenMode'].default).toBe('open');
});

test('extension normalization and file matching handle dots, case, and non-matching files', () => {
  const custom = normalizeExternalExtensions(['XLSX', ' .Docx ', '', '  ']);
  expect(isExternalOpenFile('/tmp/report.xlsx', custom)).toBe(true);
  expect(isExternalOpenFile('/tmp/Spec.DOCX', custom)).toBe(true);
  expect(isExternalOpenFile('/tmp/notes.md', custom)).toBe(false);
  expect(isExternalOpenFile('/tmp/README', custom)).toBe(false);
  expect(isExternalOpenFile(undefined, custom)).toBe(false);
  expect(isExternalOpenFile('/tmp/archive.tar.gz')).toBe(true);
});

test('handleExternalArtifact supports open, reveal, ask, and off modes with notice actions', async () => {
  const { vscode, state } = createMockVscode({ language: 'zh-cn' });
  const opened: string[] = [];
  const copiedFiles: string[] = [];
  const executed: Array<{ cmd: string; args: unknown[] }> = [];
  vscode.commands.executeCommand = async (cmd: string, ...args: unknown[]) => {
    executed.push({ cmd, args });
    return true;
  };

  const xlsxPath = '/tmp/Coco_Onboarding_India.xlsx';

  // Mode: open -> opens default app immediately, toast offers Reveal in Finder / Copy File / Copy Path on macOS
  state.infoChoiceQueue.push('在 Finder 中显示');
  expect(
    await handleExternalArtifact(vscode, xlsxPath, {
      mode: 'open',
      language: () => 'zh',
      actions: {
        platform: 'darwin',
        openWithDefaultApp: async (file) => {
          opened.push(file);
        },
        copyFileToClipboard: async (file) => {
          copiedFiles.push(file);
        },
      },
    }),
  ).toBe(true);
  await flushMicrotasks();
  expect(opened).toEqual([xlsxPath]);
  expect(state.infoNotices[0]).toEqual({
    message: '已在系统默认应用中打开 Coco_Onboarding_India.xlsx。',
    items: ['在 Finder 中显示', '复制文件', '复制路径'],
  });
  expect(executed).toHaveLength(1);
  expect(executed[0]?.cmd).toBe('revealFileInOS');
  expect((executed[0]?.args[0] as any)?.fsPath).toBe(xlsxPath);

  // Copy File action on macOS
  state.infoChoiceQueue.push('复制文件');
  await handleExternalArtifact(vscode, xlsxPath, {
    mode: 'open',
    language: () => 'zh',
    actions: {
      platform: 'darwin',
      openWithDefaultApp: async () => {},
      copyFileToClipboard: async (file) => {
        copiedFiles.push(file);
      },
    },
  });
  await flushMicrotasks();
  expect(copiedFiles).toEqual([xlsxPath]);
  expect(state.infoMessages.at(-1)).toBe('已复制文件，可直接粘贴到邮件或聊天中作为附件。');

  // Non-macOS omits Copy File and offers Reveal in File Manager + Copy Path
  state.infoNotices.length = 0;
  state.infoChoiceQueue.push('Copy Path');
  await handleExternalArtifact(vscode, xlsxPath, {
    mode: 'reveal',
    language: () => 'en',
    actions: {
      platform: 'linux',
      openWithDefaultApp: async () => {},
    },
  });
  await flushMicrotasks();
  expect(state.infoNotices[0]).toEqual({
    message: 'Revealed Coco_Onboarding_India.xlsx in file manager.',
    items: ['Open in Default App', 'Copy Path'],
  });
  expect(state.clipboardWrites).toEqual([xlsxPath]);

  // Mode: ask -> does not auto-open until user chooses
  opened.length = 0;
  state.infoChoiceQueue.push('Open in Default App');
  await handleExternalArtifact(vscode, xlsxPath, {
    mode: 'ask',
    language: () => 'en',
    actions: {
      platform: 'darwin',
      openWithDefaultApp: async (file) => {
        opened.push(file);
      },
    },
  });
  await flushMicrotasks();
  expect(opened).toEqual([xlsxPath]);

  // Mode: off -> no-op
  opened.length = 0;
  expect(
    await handleExternalArtifact(vscode, xlsxPath, {
      mode: 'off',
      language: () => 'en',
      actions: {
        platform: 'darwin',
        openWithDefaultApp: async (file) => {
          opened.push(file);
        },
      },
    }),
  ).toBe(false);
  expect(opened).toEqual([]);
});

test('openFileInOs and copyFileToOsClipboard invoke OS commands and fall back safely', async () => {
  const { vscode, state } = createMockVscode();
  const calls: Array<{ cmd: string; args: string[] }> = [];
  const fakeExec = ((cmd: string, args: string[], _opts: unknown, cb: (err: Error | null) => void) => {
    calls.push({ cmd, args });
    cb(null);
  }) as any;

  await openFileInOs(vscode, '/tmp/a.xlsx', { platform: 'darwin', executor: fakeExec });
  expect(calls.at(-1)).toEqual({ cmd: 'open', args: ['/tmp/a.xlsx'] });

  await openFileInOs(vscode, '/tmp/a.xlsx', { platform: 'linux', executor: fakeExec });
  expect(calls.at(-1)).toEqual({ cmd: 'xdg-open', args: ['/tmp/a.xlsx'] });

  // Failing spawn falls back to vscode.env.openExternal
  const failingExec = ((_cmd: string, _args: string[], _opts: unknown, cb: (err: Error | null) => void) => {
    cb(new Error('ENOENT'));
  }) as any;
  await openFileInOs(vscode, '/tmp/b.xlsx', { platform: 'darwin', executor: failingExec });
  expect(state.externalUrls.at(-1)?.fsPath).toBe('/tmp/b.xlsx');

  await openFileInOs(vscode, 'C:\\report.xlsx', { platform: 'win32', executor: fakeExec });
  expect(state.externalUrls.at(-1)?.fsPath).toBe('C:\\report.xlsx');

  await copyFileToOsClipboard('/tmp/c.xlsx', { platform: 'darwin', executor: fakeExec });
  expect(calls.at(-1)?.cmd).toBe('osascript');
  expect(calls.at(-1)?.args.slice(0, 3)).toEqual(['-l', 'JavaScript', '-e']);
  expect(calls.at(-1)?.args.at(-1)).toBe('/tmp/c.xlsx');

  await expect(
    copyFileToOsClipboard('/tmp/c.xlsx', { platform: 'linux', executor: fakeExec }),
  ).rejects.toThrow(/macOS/);
});

test('split layout intercepts unrenderable binary TabInputText tabs across columns while leaving custom viewers untouched', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const { vscode } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  vscode.TabInputText = MockTabInputText;
  vscode.TabInputCustom = MockTabInputCustom;
  const store = new TaskStore([fx.workspace], fx.home);

  const scratchDir = path.join(fx.workspace, '.inbox', 'tasks', 'alpha', 'scratch');
  fs.mkdirSync(scratchDir, { recursive: true });
  const xlsxFile = path.join(scratchDir, 'Coco_Onboarding_India.xlsx');
  const pdfFile = path.join(scratchDir, 'spec.pdf');
  const outsideXlsx = path.join(fx.base, 'outside.xlsx');
  fs.writeFileSync(xlsxFile, 'PK\x03\x04');
  fs.writeFileSync(pdfFile, '%PDF-1.7');
  fs.writeFileSync(outsideXlsx, 'PK\x03\x04');

  const commands: Array<{ cmd: string; args: unknown[] }> = [];
  const closedTabs: Array<{ tab: any; preserveFocus?: boolean }> = [];
  const handledFiles: string[] = [];

  vscode.commands.executeCommand = async (cmd: string, ...args: unknown[]) => {
    commands.push({ cmd, args });
    return true;
  };

  const tabChanges = new vscode.EventEmitter<any>();
  const groupChanges = new vscode.EventEmitter<void>();
  const group1: any = { viewColumn: vscode.ViewColumn.One, tabs: [], activeTab: undefined };
  const group2: any = { viewColumn: vscode.ViewColumn.Two, tabs: [], activeTab: undefined };
  const tabGroups: any = {
    all: [group1, group2],
    activeTabGroup: group1,
    close: async (tab: any, preserveFocus?: boolean) => {
      closedTabs.push({ tab, preserveFocus });
      group1.tabs = group1.tabs.filter((t: any) => t !== tab);
      group2.tabs = group2.tabs.filter((t: any) => t !== tab);
      if (group2.activeTab === tab) group2.activeTab = group2.tabs[0];
      if (group1.activeTab === tab) group1.activeTab = group1.tabs[0];
      return true;
    },
    onDidChangeTabs: tabChanges.event,
    onDidChangeTabGroups: groupChanges.event,
  };
  (vscode.window as any).tabGroups = tabGroups;

  const receiptTab = {
    input: new MockTabInputCustom(vscode.Uri.file(fx.receiptA), 'vscode.markdown.editor'),
    isPreview: false,
  };
  group1.tabs = [receiptTab];
  group1.activeTab = receiptTab;

  const layout = createSplitLayout(vscode, store, {
    external: {
      shouldHandle: (file) => isExternalOpenFile(file),
      handle: async (uri) => {
        handledFiles.push(uri.fsPath);
      },
    },
  });
  await flushMicrotasks();

  // 1. Clicking .xlsx from vscode.markdown.editor opens TabInputText in Column Two -> closed & opened externally
  commands.length = 0;
  const xlsxTab = { input: new MockTabInputText(vscode.Uri.file(xlsxFile)), isPreview: true };
  group2.tabs = [xlsxTab];
  group2.activeTab = xlsxTab;
  tabGroups.activeTabGroup = group2;
  await layout.handleChange({ opened: [xlsxTab], closed: [], changed: [] });
  expect(closedTabs).toEqual([{ tab: xlsxTab, preserveFocus: true }]);
  expect(handledFiles).toEqual([xlsxFile]);
  expect(commands).toEqual([]);

  // 2. Duplicate rapid open within dedup TTL closes duplicate tab without double-launching OS app
  const xlsxTabDup = { input: new MockTabInputText(vscode.Uri.file(xlsxFile)), isPreview: true };
  group2.tabs = [xlsxTabDup];
  group2.activeTab = xlsxTabDup;
  await layout.handleChange({ opened: [xlsxTabDup], closed: [], changed: [] });
  expect(closedTabs).toHaveLength(2);
  expect(handledFiles).toEqual([xlsxFile]);

  // 3. Installed PDF viewer opens .pdf as TabInputCustom -> NOT intercepted, NOT closed
  closedTabs.length = 0;
  handledFiles.length = 0;
  const pdfCustomTab = {
    input: new MockTabInputCustom(vscode.Uri.file(pdfFile), 'pdf.preview'),
    isPreview: true,
  };
  group2.tabs = [pdfCustomTab];
  group2.activeTab = pdfCustomTab;
  await layout.handleChange({ opened: [pdfCustomTab], closed: [], changed: [] });
  expect(closedTabs).toEqual([]);
  expect(handledFiles).toEqual([]);

  // 4. Outside-workspace .xlsx clicked while a receipt is open in Column One -> intercepted
  const outsideTab = { input: new MockTabInputText(vscode.Uri.file(outsideXlsx)), isPreview: true };
  group2.tabs = [pdfCustomTab, outsideTab];
  group2.activeTab = outsideTab;
  await layout.handleChange({ opened: [outsideTab], closed: [], changed: [] });
  expect(closedTabs).toEqual([{ tab: outsideTab, preserveFocus: true }]);
  expect(handledFiles).toEqual([outsideXlsx]);

  // 5. Outside-workspace .xlsx when NO Inbox receipt is open -> ignored completely
  closedTabs.length = 0;
  handledFiles.length = 0;
  const randomOutside = path.join(fx.base, 'unrelated.xlsx');
  fs.writeFileSync(randomOutside, 'PK\x03\x04');
  const plainCode = path.join(fx.base, 'app.ts');
  fs.writeFileSync(plainCode, 'export {};\n');
  const codeTab = { input: new MockTabInputText(vscode.Uri.file(plainCode)), isPreview: false };
  group1.tabs = [codeTab];
  group1.activeTab = codeTab;
  tabGroups.activeTabGroup = group1;
  await layout.handleChange({ opened: [codeTab], closed: [receiptTab], changed: [] });

  const unrelatedTab = { input: new MockTabInputText(vscode.Uri.file(randomOutside)), isPreview: false };
  group2.tabs = [unrelatedTab];
  group2.activeTab = unrelatedTab;
  tabGroups.activeTabGroup = group2;
  await layout.handleChange({ opened: [unrelatedTab], closed: [], changed: [] });
  expect(closedTabs).toEqual([]);
  expect(handledFiles).toEqual([]);

  // 6. Preview-tab replacement firing only `changed` for a brand-new workspace .docx still intercepts
  const docxFile = path.join(scratchDir, 'brief.docx');
  fs.writeFileSync(docxFile, 'PK\x03\x04');
  const docxTab = { input: new MockTabInputText(vscode.Uri.file(docxFile)), isPreview: true };
  group2.tabs = [docxTab];
  group2.activeTab = docxTab;
  await layout.handleChange({ opened: [], closed: [], changed: [docxTab] });
  expect(closedTabs).toEqual([{ tab: docxTab, preserveFocus: true }]);
  expect(handledFiles).toEqual([docxFile]);

  // 7. Manual drag (same-URI close + open in one event) is NOT intercepted
  closedTabs.length = 0;
  handledFiles.length = 0;
  const pptxFile = path.join(scratchDir, 'deck.pptx');
  fs.writeFileSync(pptxFile, 'PK\x03\x04');
  const draggedOld = { input: new MockTabInputText(vscode.Uri.file(pptxFile)), isPreview: false };
  const draggedNew = { input: new MockTabInputText(vscode.Uri.file(pptxFile)), isPreview: false };
  group1.tabs = [codeTab, draggedNew];
  group1.activeTab = draggedNew;
  tabGroups.activeTabGroup = group1;
  await layout.handleChange({ opened: [draggedNew], closed: [draggedOld], changed: [] });
  expect(closedTabs).toEqual([]);
  expect(handledFiles).toEqual([]);

  layout.dispose();
});

test('activate wires inbox.openLinkBeside to external artifact handler for binary files', async () => {
  const fx = createWorkspaceFixture(registerCleanup);
  const scratchDir = path.join(fx.workspace, '.inbox', 'tasks', 'alpha', 'scratch');
  fs.mkdirSync(scratchDir, { recursive: true });
  const xlsxFile = path.join(scratchDir, 'report.xlsx');
  fs.writeFileSync(xlsxFile, 'PK\x03\x04');

  const { vscode, state } = createMockVscode({ roots: [fx.workspace], language: 'zh-cn' });
  const opened: string[] = [];
  activate({ subscriptions: [] }, vscode, {
    home: fx.home,
    externalActions: {
      platform: 'darwin',
      openWithDefaultApp: async (file) => {
        opened.push(file);
      },
    },
  });

  await state.commands.get('inbox.openLinkBeside')!({
    href: '/.inbox/tasks/alpha/scratch/report.xlsx',
    source: fx.receiptA,
  });
  expect(opened).toEqual([fs.realpathSync(xlsxFile)]);
  expect(state.shownDocs).toEqual([]);

  // Switching config to off disables interception
  opened.length = 0;
  state.externalOpenMode = 'off';
  await state.commands.get('inbox.openLinkBeside')!({
    href: '/.inbox/tasks/alpha/scratch/report.xlsx',
    source: fx.receiptA,
  });
  expect(opened).toEqual([]);
  expect(state.shownDocs).toHaveLength(1);
});
