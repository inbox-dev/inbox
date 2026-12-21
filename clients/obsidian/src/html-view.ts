import { FileView, type ObsidianElement, type Plugin, type VaultFile, type WorkspaceLeaf } from 'obsidian';

export const HTML_PREVIEW_VIEW = 'inbox-html-preview';
export const HTML_EXTENSIONS = ['html', 'htm'];

export class HtmlPreviewView extends FileView {
  private iframeEl?: HTMLIFrameElement;

  constructor(leaf: WorkspaceLeaf) {
    super(leaf);
  }

  override getViewType(): string {
    return HTML_PREVIEW_VIEW;
  }

  override getDisplayText(): string {
    return this.file?.basename ?? this.file?.name ?? this.file?.path?.split('/').pop() ?? 'HTML Preview';
  }

  override getIcon(): string {
    return 'globe';
  }

  override canAcceptExtension(extension: string): boolean {
    return HTML_EXTENSIONS.includes((extension ?? '').toLowerCase());
  }

  override async onLoadFile(file: VaultFile): Promise<void> {
    if (!file) return;
    try {
      await super.onLoadFile(file);
    } catch {
      this.file = file;
    }
    await this.renderHtml(file);
  }

  override async onUnloadFile(file: VaultFile): Promise<void> {
    this.iframeEl = undefined;
    const host = this.resolveHost();
    host?.empty?.();
    if (file) {
      try {
        await super.onUnloadFile(file);
      } catch {
        // Ignore teardown errors on already-detached mobile leaves.
      }
    }
  }

  private resolveHost(): ObsidianElement | undefined {
    return this.contentEl ?? (this.containerEl?.children?.[1] as ObsidianElement | undefined);
  }

  async renderHtml(file: VaultFile): Promise<void> {
    const host = this.resolveHost();
    if (!host || !file) return;
    host.empty?.();
    host.addClass?.('inbox-html-preview-container');
    try {
      const vault = this.app?.vault;
      const html = (await vault?.read?.(file)) ?? (await vault?.cachedRead?.(file)) ?? '';
      const frame = host.createEl('iframe', {
        cls: 'inbox-html-preview-frame',
        attr: {
          sandbox: 'allow-scripts allow-forms allow-popups',
          title: this.getDisplayText(),
        },
      });
      frame.srcdoc = html;
      this.iframeEl = frame;
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      host.createEl('p', { text: `Failed to render HTML: ${msg}` });
    }
  }

  getIframe(): HTMLIFrameElement | undefined {
    return this.iframeEl;
  }
}

export function registerHtmlPreview(plugin: Plugin): void {
  plugin.registerView(HTML_PREVIEW_VIEW, (leaf) => new HtmlPreviewView(leaf));
  for (const ext of HTML_EXTENSIONS) {
    try {
      plugin.registerExtensions?.([ext], HTML_PREVIEW_VIEW);
    } catch {
      // Extension already registered by another plugin or prior load; keep plugin alive.
    }
  }
}
