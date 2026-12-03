export type TaskStatus = 'needs-you' | 'your-todo' | 'running' | 'review' | 'later' | 'closed';

export type TaskAction = 'stop' | 'later' | 'now' | 'close' | 'restore';

export type ErrorCode =
  | 'EMPTY_REPLY'
  | 'REPLY_TOO_LARGE'
  | 'CONFLICT'
  | 'EMPTY_REQUEST'
  | 'INVALID_ACTION'
  | 'INVALID_LOCATION'
  | 'ATTACHMENT_TOO_LARGE'
  | 'INVALID_LINK'
  | 'UNSUPPORTED_LINK'
  | 'LINK_NEEDS_SOURCE'
  | 'FILE_NOT_FOUND'
  | 'IO_ERROR';

export interface WorkspaceRef {
  root: string;
  kind: 'inbox';
  label: string;
}

export interface TaskRecord {
  key: string;
  workspace: WorkspaceRef;
  id: string;
  dir: string;
  receipt: string;
  request: string;
  replies: string;
  attachments: string;
  scratch: string;
  progress: string;
  title: string;
  project: string;
  status: TaskStatus;
  updated: number;
  fault?: string;
}

export interface ProjectGroup {
  workspace: WorkspaceRef;
  name: string;
  dir: string;
  indexPath: string;
  active: TaskRecord[];
  archived: TaskRecord[];
}

export interface ApiProjectSummary {
  name: string;
  path: string;
  index_path: string;
  active_count: number;
  archived_count: number;
  artifact_count: number;
  knowledge_count: number;
  last_updated?: string;
}

export interface ReceiptSnapshot {
  text: string;
  version: string;
  answer: string;
}

export interface SplitAnswerResult {
  head: string;
  tail: string;
  answer: string;
}

export interface QueueReplyResult {
  state: 'queued';
  id: string;
  duplicate: boolean;
}

export interface AttachmentResult {
  path: string;
  markdown: string;
}

export interface NewTaskAttachment {
  name: string;
  bytes: Uint8Array | Buffer;
}

export interface SubmitNewResult {
  path: string;
  state: 'written';
  id: string;
}

export interface ParsedWebLink {
  kind: 'web';
  target: string;
  source?: string;
}

export interface ParsedFileLink {
  kind: 'file';
  target: string;
  source?: string;
  line?: number;
  column?: number;
  endLine?: number;
}

export interface ParsedTaskLink {
  kind: 'task';
  target: string;
  source?: string;
  line?: number;
  column?: number;
  endLine?: number;
  task: TaskRecord;
}

export type ParsedLink = ParsedWebLink | ParsedFileLink | ParsedTaskLink;

export interface ApiEndpointInfo {
  protocol_version: 1;
  transport: 'unix' | 'tcp';
  socket?: string;
  url?: string;
  token?: string;
  pid?: number;
  started_at?: string;
}

export interface ApiWorkspaceInfo {
  protocol_version: number;
  root: string;
  language: string;
  watcher_running: boolean;
  config_state: string;
  config_message?: string;
  config_updated?: string;
  default_executor: string;
  default_project: string;
  projects: Record<string, string>;
  engines: string[];
}

export interface ApiTaskPaths {
  dir: string;
  receipt: string;
  request: string;
  replies: string;
  attachments: string;
  scratch: string;
  progress: string;
}

export interface ApiTaskSummary {
  id: string;
  title?: string;
  status: TaskStatus;
  project?: string;
  goal?: string;
  parent?: string;
  engine?: string;
  model?: string;
  effort?: string;
  round?: number;
  context_tokens?: number;
  context_window?: number;
  fault?: string;
  updated?: string;
  mtime_ms?: number;
  usage?: unknown;
  quota?: unknown;
  paths?: ApiTaskPaths;
}

export interface ApiTaskDetail extends ApiTaskSummary {
  session_id?: string;
  queued?: boolean;
  pending?: string;
}

export interface ApiReceiptView {
  id: string;
  status: TaskStatus;
  version: string;
  text: string;
  answer: string;
  frontmatter: Record<string, string>;
  updated?: string;
  mtime_ms?: number;
}

export interface ApiProgressView {
  id: string;
  text: string;
  lines: string[];
  truncated: boolean;
}

export interface ApiSubmitTaskPayload {
  id?: string;
  text: string;
  project?: string;
  goal?: string;
  parent?: string;
  engine?: string;
  model?: string;
  effort?: string;
  plugin?: string;
  attachments?: Array<{
    name?: string;
    content_base64?: string;
    source_path?: string;
  }>;
}

export interface ApiSubmitTaskResponse {
  id: string;
  path: string;
  state: string;
}

export interface ApiSubmitReplyResponse {
  id: string;
  task_id: string;
  state: string;
  duplicate: boolean;
}

export interface ApiAttachmentResponse {
  path: string;
  relative_path: string;
  markdown: string;
}

export interface ApiResolveLinkResponse {
  kind: 'web' | 'file' | 'task';
  target: string;
  source?: string;
  task_id?: string;
  line?: number;
  column?: number;
  end_line?: number;
}

export interface ApiSearchMatch {
  id: string;
  status: string;
  title?: string;
  excerpt: string;
  path: string;
}

export interface InboxEvent {
  type: string;
  task_id?: string;
  status?: string;
  message?: string;
  timestamp?: string;
  data?: Record<string, unknown>;
}

export interface EventSubscriptionHandlers {
  onEvent?: (event: InboxEvent) => void;
  onError?: (error: Error) => void;
  onClose?: () => void;
}

export interface Disposable {
  dispose(): void;
}
