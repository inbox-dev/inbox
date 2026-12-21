declare module 'electron' {
  export const shell: {
    openPath(path: string): Promise<string>;
    openExternal(url: string): Promise<void>;
  };
}

declare module 'obsidian' {
  export interface ObsidianElement extends HTMLElement {
    empty(): void;
    addClass(cls: string): void;
    setText(text: string): void;
    createEl<K extends keyof HTMLElementTagNameMap>(
      tag: K,
      opts?: { text?: string; cls?: string; attr?: Record<string, string> },
    ): HTMLElementTagNameMap[K] & ObsidianElement;
    createEl(
      tag: string,
      opts?: { text?: string; cls?: string; attr?: Record<string, string> },
    ): ObsidianElement;
    createDiv(opts?: { text?: string; cls?: string }): HTMLDivElement & ObsidianElement;
  }

  export interface WorkspaceLeaf {
    parent?: unknown;
    view: any;
    setViewState(state: { type: string; active?: boolean }): Promise<void>;
    openFile(file: unknown, options?: Record<string, unknown>): Promise<void>;
  }

  export interface VaultFile {
    basename?: string;
    name?: string;
    extension?: string;
    path?: string;
  }

  export interface ObsidianEditor {
    getValue?(): string;
    setValue?(content: string): void;
    replaceSelection(replacement: string): void;
    lastLine?(): number;
    setCursor?(pos: { line: number; ch: number }): void;
    scrollIntoView?(
      range: { from: { line: number; ch: number }; to: { line: number; ch: number } },
      center?: boolean,
    ): void;
    focus?(): void;
  }

  export const Platform: {
    isMobile?: boolean;
    isDesktop?: boolean;
  };

  export interface App {
    vault: {
      adapter: { getBasePath?: () => string };
      getAbstractFileByPath(path: string): VaultFile | null;
      cachedRead?(file: VaultFile): Promise<string>;
      read?(file: VaultFile): Promise<string>;
      modify?(file: VaultFile, data: string): Promise<void>;
      on?(event: string, callback: (...args: any[]) => unknown): unknown;
    };
    workspace: {
      getMostRecentLeaf?(): WorkspaceLeaf | null;
      getLeavesOfType(type: string): WorkspaceLeaf[];
      getLeaf(split: string, direction?: string): WorkspaceLeaf;
      revealLeaf(leaf: WorkspaceLeaf): void;
      setActiveLeaf?(leaf: WorkspaceLeaf, params?: { focus?: boolean }): void;
      on(event: string, callback: (...args: any[]) => unknown): unknown;
      openLinkText?(
        linktext: string,
        sourcePath: string,
        newLeaf?: unknown,
        openViewState?: unknown,
      ): Promise<void>;
    };
  }

  export class Plugin {
    app: App;
    constructor(app: App, manifest?: unknown);
    loadData(): Promise<any>;
    saveData(data: any): Promise<void>;
    registerView(type: string, creator: (leaf: WorkspaceLeaf) => ItemView): void;
    registerExtensions?(extensions: string[], viewType: string): void;
    addCommand?(command: {
      id: string;
      name: string;
      hotkeys?: Array<{ modifiers: string[]; key: string }>;
      editorCheckCallback?: (checking: boolean, editor: ObsidianEditor, ctx: any) => boolean | undefined;
      callback?: () => unknown;
    }): unknown;
    registerEvent(ref: unknown): void;
    registerDomEvent?(
      el: HTMLElement | Document | Window,
      type: string,
      callback: (evt: any) => unknown,
      options?: boolean | AddEventListenerOptions,
    ): void;
    registerInterval(id: number): void;
    onunload?(): void;
  }

  export class ItemView {
    app: App;
    leaf: WorkspaceLeaf;
    containerEl?: HTMLElement;
    contentEl: ObsidianElement;
    constructor(leaf: WorkspaceLeaf);
    getViewType(): string;
    getDisplayText(): string;
    getIcon(): string;
    onOpen(): Promise<void> | void;
  }

  export class FileView extends ItemView {
    file: VaultFile | null;
    canAcceptExtension?(extension: string): boolean;
    onLoadFile(file: VaultFile): Promise<void>;
    onUnloadFile(file: VaultFile): Promise<void>;
  }

  export const MarkdownRenderer: {
    render(
      app: App,
      markdown: string,
      el: ObsidianElement,
      sourcePath: string,
      component: unknown,
    ): Promise<void>;
  };

  export class Notice {
    constructor(message: string);
  }

  export abstract class FuzzySuggestModal<T> {
    app: App;
    inputEl?: HTMLInputElement;
    scope?: {
      register(modifiers: string[], key: string, cb: (evt: KeyboardEvent) => boolean | undefined): void;
    };
    chooser?: {
      selectedItem: number;
      values?: unknown[];
      setSelectedItem(idx: number, scroll?: boolean): void;
    };
    constructor(app: App);
    setPlaceholder(placeholder: string): void;
    abstract getItems(): T[];
    abstract getItemText(item: T): string;
    abstract onChooseItem(item: T, evt: MouseEvent | KeyboardEvent): void;
    open(): void;
    close(): void;
  }
}
