import type { ErrorCode, TaskStatus } from './types.ts';

type MessageKey = ErrorCode | `status.${TaskStatus}`;

const messages: Record<'en' | 'zh', Record<MessageKey, string>> = {
  en: {
    'status.needs-you': 'Needs you',
    'status.your-todo': 'Your action',
    'status.running': 'Running',
    'status.review': 'Ready to review',
    'status.later': 'Paused',
    'status.closed': 'Closed',
    EMPTY_REPLY: 'Enter a reply.',
    REPLY_TOO_LARGE: 'The reply exceeds 8 MiB. Use an attachment.',
    CONFLICT: 'The receipt has changed or has a pending reply. Review the receipt before submitting again.',
    EMPTY_REQUEST: 'Enter a task request.',
    INVALID_ACTION: 'This task action is unavailable.',
    INVALID_LOCATION: 'Choose a canonical file in an Inbox workspace.',
    ATTACHMENT_TOO_LARGE: 'The attachment exceeds 100 MiB.',
    INVALID_LINK: 'The link is invalid.',
    UNSUPPORTED_LINK: 'This link protocol is unsupported.',
    LINK_NEEDS_SOURCE: 'The relative link needs a source file.',
    FILE_NOT_FOUND: 'The file could not be found.',
    IO_ERROR: 'Inbox could not access the file.',
  },
  zh: {
    'status.needs-you': '待处理',
    'status.your-todo': '待你操作',
    'status.running': '进行中',
    'status.review': '完成待看',
    'status.later': '暂缓',
    'status.closed': '已归档',
    EMPTY_REPLY: '请输入答复。',
    REPLY_TOO_LARGE: '答复超过 8 MiB，请改用附件。',
    CONFLICT: '回执已有更新或有待处理的答复，请检查后再提交。',
    EMPTY_REQUEST: '请输入委托内容。',
    INVALID_ACTION: '当前任务无法执行此操作。',
    INVALID_LOCATION: '请选择 Inbox 工作区中的原始文件。',
    ATTACHMENT_TOO_LARGE: '附件超过 100 MiB。',
    INVALID_LINK: '链接无效。',
    UNSUPPORTED_LINK: '不支持此链接协议。',
    LINK_NEEDS_SOURCE: '相对链接需要来源文件。',
    FILE_NOT_FOUND: '找不到文件。',
    IO_ERROR: 'Inbox 无法访问文件。',
  },
};

export const STATUSES: readonly TaskStatus[] = Object.freeze([
  'needs-you',
  'your-todo',
  'running',
  'review',
  'later',
  'closed',
]);

export const ERROR_CODES: Readonly<Record<ErrorCode, ErrorCode>> = Object.freeze(
  Object.fromEntries(
    (Object.keys(messages.en) as MessageKey[])
      .filter((key): key is ErrorCode => !key.startsWith('status.'))
      .map((key) => [key, key]),
  ) as Record<ErrorCode, ErrorCode>,
);

export function localize(language: string | undefined, key: string): string {
  const table = messages[/^zh(?:[-_]|$)/i.test(language || '') ? 'zh' : 'en'] as Record<string, string>;
  return table[key] ?? key;
}

export class CoreError extends Error {
  readonly code: ErrorCode;
  readonly details: Record<string, unknown>;

  constructor(code: ErrorCode, details: Record<string, unknown> = {}) {
    super(localize('en', code));
    this.name = 'CoreError';
    this.code = code;
    this.details = details;
  }
}

export function localizeError(error: unknown, language?: string): string {
  const errObj = error as { code?: string; details?: { path?: string }; path?: string } | undefined;
  const code: ErrorCode =
    errObj?.code && Object.hasOwn(ERROR_CODES, errObj.code) ? (errObj.code as ErrorCode) : 'IO_ERROR';
  const text = localize(language, code);
  const file = errObj?.details?.path ?? errObj?.path;
  return file ? `${text} (${file})` : text;
}
