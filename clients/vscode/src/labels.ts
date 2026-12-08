export const LABELS = {
  en: {
    openLinkBeside: 'Open link beside receipt',
    pasteAttachment: 'Paste as Inbox attachment',
    pasteClipboardInserted: 'Inserted attachment link into Inbox document.',
    pasteClipboardEmpty: 'Clipboard has no image, file, or long text to attach.',
    pasteClipboardUnsupported: 'Open new.md or a task receipt to paste Inbox attachments.',
  },
  zh: {
    openLinkBeside: '在右侧分屏打开链接',
    pasteAttachment: '粘贴为 Inbox 附件',
    pasteClipboardInserted: '已写入附件链接到当前 Inbox 文档。',
    pasteClipboardEmpty: '剪贴板中没有可附加的图片、文件或超长文本。',
    pasteClipboardUnsupported: '请先打开 new.md 或任务回执再粘贴 Inbox 附件。',
  },
} as const;

export type LabelKey = keyof typeof LABELS.en;

export function label(language: string, key: LabelKey): string {
  return (language === 'zh' ? LABELS.zh : LABELS.en)[key];
}
