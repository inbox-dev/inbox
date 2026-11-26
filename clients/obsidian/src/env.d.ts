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
    appendText(text: string): void;
    createEl<K extends keyof HTMLElementTagNameMap>(
      tag: K,
      opts?: { text?: string; cls?: string; value?: string; attr?: Record<string, string> },
    ): HTMLElementTagNameMap[K] & ObsidianElement;
    createEl(
      tag: string,
      opts?: { text?: string; cls?: string; value?: string; attr?: Record<string, string> },
    ): ObsidianElement;
    createDiv(opts?: { text?: string; cls?: string }): HTMLDivElement & ObsidianElement;
    createSpan(opts?: { text?: string; cls?: string }): HTMLSpanElement & ObsidianElement;
  }

  export interface WorkspaceLeaf {
    parent?: unknown;
    view: any;
    setViewState(state: { type: string; active?: boolean }): Promise<void>;
    openFile(file: unknown, options?: Record<string, unknown>): Promise<void>;
  }

  export interface VaultFile {
    extension?: string;
    path?: string;
  }

  export interface App {
    vault: {
      adapter: { getBasePath?: () => string };
      getAbstractFileByPath(path: string): VaultFile | null;
    };
    workspace: {
      activeLeaf?: WorkspaceLeaf | null;
      getLeavesOfType(type: string): WorkspaceLeaf[];
      getLeftLeaf(split: boolean): WorkspaceLeaf | null;
      getLeaf(split: string, direction: string): WorkspaceLeaf;
      revealLeaf(leaf: WorkspaceLeaf): void;
      setActiveLeaf(leaf: WorkspaceLeaf, opts?: { focus?: boolean }): void;
      on(event: string, callback: (...args: any[]) => unknown): unknown;
    };
  }

  export class Plugin {
    app: App;
    constructor(app: App, manifest?: unknown);
    loadData(): Promise<any>;
    saveData(data: any): Promise<void>;
    registerView(type: string, creator: (leaf: WorkspaceLeaf) => ItemView): void;
    addSettingTab(tab: PluginSettingTab): void;
    addRibbonIcon(icon: string, title: string, callback: () => unknown): void;
    addCommand(command: { id: string; name: string; callback: () => unknown }): void;
    registerEvent(ref: unknown): void;
    registerInterval(id: number): void;
  }

  export class ItemView {
    app: App;
    leaf: WorkspaceLeaf;
    contentEl: ObsidianElement;
    constructor(leaf: WorkspaceLeaf);
    getViewType(): string;
    getDisplayText(): string;
    getIcon(): string;
    onOpen(): Promise<void> | void;
  }

  export class Modal {
    app: App;
    contentEl: ObsidianElement;
    constructor(app: App);
    open(): void;
    close(): void;
    onOpen(): void;
    onClose(): void;
  }

  export class PluginSettingTab {
    app: App;
    containerEl: ObsidianElement;
    constructor(app: App, plugin: Plugin);
    display(): void;
  }

  export class Setting {
    constructor(containerEl: ObsidianElement);
    setName(name: string): this;
    setDesc(desc: string): this;
    addTextArea(
      cb: (text: { setValue(v: string): void; onChange(cb: (v: string) => unknown): void }) => void,
    ): this;
  }

  export const MarkdownRenderer: {
    renderMarkdown(
      markdown: string,
      el: ObsidianElement,
      sourcePath: string,
      component: unknown,
    ): Promise<void>;
  };

  export class Notice {
    constructor(message: string);
  }

  export const moment: { locale(): string } | undefined;
  export const addIcon: ((iconId: string, svgContent: string) => void) | undefined;
}
