export const LABELS = {
  en: {
    openLinkBeside: 'Open link beside receipt',
    pasteAttachment: 'Paste as Inbox attachment',
    pasteClipboardInserted: 'Inserted attachment link into Inbox document.',
    pasteClipboardEmpty: 'Clipboard has no image, file, or long text to attach.',
    pasteClipboardUnsupported: 'Open new.md or a task receipt to paste Inbox attachments.',
    externalOpenedMessage: 'Opened {name} in default app.',
    externalRevealedFinderMessage: 'Revealed {name} in Finder.',
    externalRevealedFolderMessage: 'Revealed {name} in file manager.',
    externalAskMessage: '{name} cannot be previewed in VS Code.',
    externalOpenDefault: 'Open in Default App',
    externalRevealFinder: 'Reveal in Finder',
    externalRevealFolder: 'Reveal in File Manager',
    externalCopyFile: 'Copy File',
    externalCopyPath: 'Copy Path',
    externalCopiedFile: 'Copied file to clipboard — paste directly as an attachment.',
    externalCopiedPath: 'Copied file path to clipboard.',
  },
  zh: {
    openLinkBeside: '在右侧分屏打开链接',
    pasteAttachment: '粘贴为 Inbox 附件',
    pasteClipboardInserted: '已写入附件链接到当前 Inbox 文档。',
    pasteClipboardEmpty: '剪贴板中没有可附加的图片、文件或超长文本。',
    pasteClipboardUnsupported: '请先打开 new.md 或任务回执再粘贴 Inbox 附件。',
    externalOpenedMessage: '已在系统默认应用中打开 {name}。',
    externalRevealedFinderMessage: '已在 Finder 中显示 {name}。',
    externalRevealedFolderMessage: '已在文件管理器中显示 {name}。',
    externalAskMessage: '无法在 VS Code 中预览 {name}。',
    externalOpenDefault: '用系统默认应用打开',
    externalRevealFinder: '在 Finder 中显示',
    externalRevealFolder: '在文件管理器中显示',
    externalCopyFile: '复制文件',
    externalCopyPath: '复制路径',
    externalCopiedFile: '已复制文件，可直接粘贴到邮件或聊天中作为附件。',
    externalCopiedPath: '已复制文件路径到剪贴板。',
  },
} as const;

export type LabelKey = keyof typeof LABELS.en;

export function label(language: string, key: LabelKey): string {
  return (language === 'zh' ? LABELS.zh : LABELS.en)[key];
}
