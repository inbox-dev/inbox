export interface VsUri {
  readonly scheme: string;
  readonly path: string;
  readonly query: string;
  readonly fsPath: string;
  toString(): string;
}

export interface VsPosition {
  readonly line: number;
  readonly character: number;
}

export interface VsRange {
  readonly start: VsPosition;
  readonly end: VsPosition;
}

export interface VsDisposable {
  dispose(): void;
}

export interface VsEventEmitter<T = void> extends VsDisposable {
  readonly event: (listener: (e: T) => unknown) => VsDisposable;
  fire(data?: T): void;
}

export interface VsTextDocument {
  readonly uri: VsUri;
  readonly version?: number;
  getText(): string;
  positionAt(offset: number): VsPosition;
}

export interface VsTextEditor {
  readonly document: VsTextDocument;
  readonly selection?: VsRange;
  revealRange?(range: VsRange, revealType?: number): void;
}

export interface VsTabInput {
  readonly uri?: VsUri;
  readonly viewType?: string;
}

export interface VsTab {
  readonly input?: VsTabInput;
  readonly isPreview?: boolean;
}

export interface VsTabGroup {
  readonly viewColumn?: number;
  readonly activeTab?: VsTab;
  readonly tabs?: readonly VsTab[];
}

export interface VsTabChangeEvent {
  readonly opened?: readonly VsTab[];
  readonly closed?: readonly VsTab[];
  readonly changed?: readonly VsTab[];
}

export interface VsTreeItem {
  label: string;
  collapsibleState?: number;
  bucket?: 'action' | 'doing' | 'done' | 'later';
  status?: string;
  description?: string;
  tooltip?: string;
  resourceUri?: VsUri;
  contextValue?: string;
  command?: { command: string; title: string; arguments?: unknown[] };
  taskKey?: string;
  nodeKind?: 'project' | 'section' | 'task' | 'index';
  projectKey?: string;
  sectionKind?: 'active' | 'archived';
}

export interface VsDocumentLink {
  range: VsRange;
  target?: VsUri;
  tooltip?: string;
}

export interface VsDocumentDropOrPasteEditKind {
  readonly value: string;
  append(...parts: string[]): VsDocumentDropOrPasteEditKind;
}

export interface VsDocumentPasteEdit {
  insertText: string;
  title: string;
  kind: VsDocumentDropOrPasteEditKind;
  inboxAttachment?: {
    context: unknown;
    bytes: Buffer;
    name: string;
    documentPath: string;
  };
  inboxFiles?: {
    context: unknown;
    files: string[];
    documentPath: string;
  };
}

export interface VsDataTransferItem {
  asString(): Promise<string>;
  asFile(): { name?: string; data(): Promise<Uint8Array> } | undefined;
}

export interface VsDataTransfer {
  get(mimeType: string): VsDataTransferItem | undefined;
}

export interface VsWorkspaceEdit {
  insert(uri: VsUri, position: VsPosition, newText: string): void;
  replace(uri: VsUri, range: VsRange, newText: string): void;
}

export interface VsFileSystemWatcher extends VsDisposable {
  onDidCreate(listener: (uri: VsUri) => unknown): VsDisposable;
  onDidChange(listener: (uri: VsUri) => unknown): VsDisposable;
  onDidDelete(listener: (uri: VsUri) => unknown): VsDisposable;
}

export interface VsExtensionContext {
  subscriptions: VsDisposable[];
}

export interface VsCodeApi {
  Uri: {
    file(path: string): VsUri;
    from(components: { scheme: string; path?: string; query?: string }): VsUri;
    parse(value: string): VsUri;
  };
  Position: new (line: number, character: number) => VsPosition;
  Range: {
    new (start: VsPosition, end: VsPosition): VsRange;
    new (startLine: number, startChar: number, endLine: number, endChar: number): VsRange;
  };
  TreeItem: new (label: string, collapsibleState?: number) => VsTreeItem;
  TreeItemCollapsibleState: { None: number; Collapsed: number; Expanded: number };
  EventEmitter: new <T = void>() => VsEventEmitter<T>;
  DocumentLink: new (range: VsRange, target?: VsUri) => VsDocumentLink;
  DocumentDropOrPasteEditKind: (new (
    value: string,
  ) => VsDocumentDropOrPasteEditKind) & {
    Empty?: VsDocumentDropOrPasteEditKind;
  };
  DocumentPasteEdit: new (
    insertText: string,
    title: string,
    kind: VsDocumentDropOrPasteEditKind,
  ) => VsDocumentPasteEdit;
  WorkspaceEdit: new () => VsWorkspaceEdit;
  TabInputText?: new (...args: any[]) => VsTabInput;
  TabInputCustom?: new (...args: any[]) => VsTabInput;
  RelativePattern: new (base: string, pattern: string) => unknown;
  ViewColumn: { One: number; Two: number; Beside: number };
  TextEditorRevealType: { InCenter: number };
  env: {
    language?: string;
    openExternal(target: VsUri): Promise<boolean> | boolean;
    clipboard?: { readText?(): Promise<string>; writeText?(value: string): Promise<void> | void };
  };
  window: {
    readonly activeTextEditor?: VsTextEditor;
    readonly tabGroups?: {
      readonly all?: readonly VsTabGroup[];
      readonly activeTabGroup?: VsTabGroup;
      close?: (tab: VsTab | readonly VsTab[], preserveFocus?: boolean) => Promise<boolean> | boolean;
      onDidChangeTabs?: (listener: (event: VsTabChangeEvent) => unknown) => VsDisposable;
      onDidChangeTabGroups?: (listener: () => unknown) => VsDisposable;
    };
    onDidChangeActiveTextEditor?: (listener: () => unknown) => VsDisposable;
    registerTreeDataProvider(viewId: string, provider: unknown): VsDisposable;
    showTextDocument(uri: VsUri, options?: Record<string, unknown>): Promise<VsTextEditor>;
    showQuickPick<T extends { label: string }>(
      items: T[],
      options?: { placeHolder?: string },
    ): Promise<T | undefined>;
    showInformationMessage(message: string, ...items: string[]): Promise<string | undefined> | unknown;
    showErrorMessage(message: string): unknown;
  };
  workspace: {
    readonly workspaceFolders?: readonly { uri: VsUri }[];
    readonly textDocuments?: readonly VsTextDocument[];
    getConfiguration(section: string): { get<T>(key: string, defaultValue: T): T };
    registerTextDocumentContentProvider(scheme: string, provider: unknown): VsDisposable;
    onDidOpenTextDocument(listener: (doc: VsTextDocument) => unknown): VsDisposable;
    onDidSaveTextDocument(listener: (doc: VsTextDocument) => unknown): VsDisposable;
    onDidChangeConfiguration?: (
      listener: (event: { affectsConfiguration?: (section: string) => boolean }) => unknown,
    ) => VsDisposable;
    onDidChangeWorkspaceFolders?: (listener: () => unknown) => VsDisposable;
    createFileSystemWatcher(pattern: unknown): VsFileSystemWatcher;
    openTextDocument(uri: VsUri): Promise<VsTextDocument>;
    applyEdit(edit: VsWorkspaceEdit): Promise<boolean>;
  };
  languages: {
    registerDocumentLinkProvider(selector: string, provider: unknown): VsDisposable;
    registerDocumentPasteEditProvider(selector: string, provider: unknown, metadata: unknown): VsDisposable;
  };
  commands: {
    registerCommand(command: string, callback: (...args: any[]) => unknown): VsDisposable;
    executeCommand?: (command: string, ...args: unknown[]) => Promise<unknown>;
  };
}
