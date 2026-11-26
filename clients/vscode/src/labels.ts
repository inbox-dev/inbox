const labels = {
  en: {
    openLinkBeside: 'Open link beside receipt',
    pasteAttachment: 'Paste as Inbox attachment',
    newTask: 'Choose an Inbox workspace',
    openReceipt: 'Open receipt',
    openProjectIndex: 'Open project index',
    searchPlaceholder: 'Search active and archived tasks…',
    noSearchResults: 'No matching tasks found',
    activeGroup: 'active',
    archiveGroup: 'archive',
    projectIndex: 'INDEX.md',
    replyQueued: 'Reply queued',
    stop: 'Stop',
  },
  zh: {
    openLinkBeside: '在回执右侧打开链接',
    pasteAttachment: '粘贴为 Inbox 附件',
    newTask: '选择 Inbox 工作区',
    openReceipt: '打开回执',
    openProjectIndex: '打开项目总览',
    searchPlaceholder: '搜索活跃与归档任务…',
    noSearchResults: '未找到匹配任务',
    activeGroup: 'active',
    archiveGroup: 'archive',
    projectIndex: 'INDEX.md',
    replyQueued: '答复已排队',
    stop: '停止',
  },
} as const;

export type LabelKey = keyof typeof labels.en;

export function label(language: string, key: LabelKey): string {
  const table = language === 'zh' ? labels.zh : labels.en;
  return table[key] ?? labels.en[key] ?? key;
}
