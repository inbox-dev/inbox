import { FileView, type Plugin, type VaultFile, type WorkspaceLeaf } from 'obsidian';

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

  override async onLoadFile(file: VaultFile): Promise<void> {
    await super.onLoadFile(file);
    await this.renderHtml(file);
  }

  override async onUnloadFile(file: VaultFile): Promise<void> {
    this.iframeEl = undefined;
    this.contentEl?.empty?.();
    await super.onUnloadFile(file);
  }

  async renderHtml(file: VaultFile): Promise<void> {
    const html = (await this.app.vault.read?.(file)) ?? (await this.app.vault.cachedRead?.(file)) ?? '';
    this.contentEl.empty();
    this.contentEl.addClass('inbox-html-preview-container');
    const frame = this.contentEl.createEl('iframe', {
      cls: 'inbox-html-preview-frame',
      attr: {
        sandbox: 'allow-scripts allow-forms',
        title: this.getDisplayText(),
      },
    });
    frame.srcdoc = html;
    this.iframeEl = frame;
  }

  getIframe(): HTMLIFrameElement | undefined {
    return this.iframeEl;
  }
}

export function registerHtmlPreview(plugin: Plugin): void {
  plugin.registerView(HTML_PREVIEW_VIEW, (leaf) => new HtmlPreviewView(leaf));
  plugin.registerExtensions?.(HTML_EXTENSIONS, HTML_PREVIEW_VIEW);
}
