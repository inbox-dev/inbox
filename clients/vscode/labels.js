'use strict';

const labels = {
  en: {
    openLinkBeside: 'Open link beside receipt',
    pasteAttachment: 'Paste as Inbox attachment',
    newTask: 'Choose an Inbox workspace',
    openReceipt: 'Open receipt',
    replyQueued: 'Reply queued',
    stop: 'Stop',
  },
  zh: {
    openLinkBeside: '在回执右侧打开链接',
    pasteAttachment: '粘贴为 Inbox 附件',
    newTask: '选择 Inbox 工作区',
    openReceipt: '打开回执',
    replyQueued: '答复已排队',
    stop: '停止',
  },
};

function label(language, key) {
  return (labels[language] || labels.en)[key] || labels.en[key] || key;
}

module.exports = { label };
