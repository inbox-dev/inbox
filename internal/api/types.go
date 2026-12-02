// Package api implements Inbox Client Interface v1 over local IPC (Unix socket
// or authenticated loopback HTTP+SSE) and equivalent CLI JSON commands.
package api

import (
	"encoding/json"
	"errors"
)

const ProtocolVersion = 1

var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrInvalidInput = errors.New("invalid input")
	ErrTooLarge     = errors.New("payload too large")
)

type EndpointInfo struct {
	ProtocolVersion int    `json:"protocol_version"`
	PID             int    `json:"pid"`
	Transport       string `json:"transport"` // "unix" or "tcp"
	Socket          string `json:"socket,omitempty"`
	URL             string `json:"url,omitempty"`
	Token           string `json:"token,omitempty"`
	StartedAt       string `json:"started_at"`
}

type WorkspaceInfo struct {
	ProtocolVersion int               `json:"protocol_version"`
	Root            string            `json:"root"`
	Language        string            `json:"language"`
	WatcherRunning  bool              `json:"watcher_running"`
	ConfigState     string            `json:"config_state"`
	ConfigMessage   string            `json:"config_message,omitempty"`
	ConfigUpdated   string            `json:"config_updated,omitempty"`
	DefaultExecutor string            `json:"default_executor"`
	DefaultProject  string            `json:"default_project,omitempty"`
	Projects        map[string]string `json:"projects"`
	Engines         []string          `json:"engines"`
}

type TaskPaths struct {
	Dir         string `json:"dir"`
	Receipt     string `json:"receipt"`
	Request     string `json:"request"`
	Replies     string `json:"replies"`
	Attachments string `json:"attachments"`
	Scratch     string `json:"scratch"`
	Progress    string `json:"progress"`
}

type TaskSummary struct {
	ID            string          `json:"id"`
	Title         string          `json:"title,omitempty"`
	Status        string          `json:"status"`
	Project       string          `json:"project,omitempty"`
	Goal          string          `json:"goal,omitempty"`
	Parent        string          `json:"parent,omitempty"`
	Engine        string          `json:"engine,omitempty"`
	Model         string          `json:"model,omitempty"`
	Effort        string          `json:"effort,omitempty"`
	Round         int             `json:"round"`
	ContextTokens int64           `json:"context_tokens,omitempty"`
	ContextWindow int64           `json:"context_window,omitempty"`
	Fault         string          `json:"fault,omitempty"`
	Updated       string          `json:"updated,omitempty"`
	MtimeMs       int64           `json:"mtime_ms"`
	Usage         json.RawMessage `json:"usage,omitempty"`
	Quota         json.RawMessage `json:"quota,omitempty"`
	Paths         TaskPaths       `json:"paths"`
}

type TaskDetail struct {
	TaskSummary
	SessionID string `json:"session_id,omitempty"`
	Queued    bool   `json:"queued,omitempty"`
	Pending   string `json:"pending,omitempty"`
}

type ReceiptView struct {
	ID          string            `json:"id"`
	Status      string            `json:"status"`
	Version     string            `json:"version"`
	Text        string            `json:"text"`
	Answer      string            `json:"answer"`
	Frontmatter map[string]string `json:"frontmatter"`
	Updated     string            `json:"updated,omitempty"`
	MtimeMs     int64             `json:"mtime_ms"`
}

type ProgressView struct {
	ID        string   `json:"id"`
	Text      string   `json:"text"`
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated"`
}

type AttachmentInput struct {
	Name          string `json:"name"`
	ContentBase64 string `json:"content_base64,omitempty"`
	SourcePath    string `json:"source_path,omitempty"`
}

type SubmitTaskRequest struct {
	ID          string            `json:"id,omitempty"`
	Text        string            `json:"text"`
	Project     string            `json:"project,omitempty"`
	Goal        string            `json:"goal,omitempty"`
	Parent      string            `json:"parent,omitempty"`
	Engine      string            `json:"engine,omitempty"`
	Model       string            `json:"model,omitempty"`
	Effort      string            `json:"effort,omitempty"`
	Plugin      string            `json:"plugin,omitempty"`
	Attachments []AttachmentInput `json:"attachments,omitempty"`
}

type SubmitTaskResponse struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	State string `json:"state"`
}

type SubmitReplyRequest struct {
	Text            string `json:"text"`
	ExpectedVersion string `json:"expected_version,omitempty"`
}

type SubmitReplyResponse struct {
	ID        string `json:"id"`
	TaskID    string `json:"task_id"`
	State     string `json:"state"`
	Duplicate bool   `json:"duplicate"`
}

type ActionRequest struct {
	Action          string `json:"action"`
	ExpectedVersion string `json:"expected_version,omitempty"`
}

type AttachmentResponse struct {
	Path         string `json:"path"`
	RelativePath string `json:"relative_path"`
	Markdown     string `json:"markdown"`
}

type ResolveLinkRequest struct {
	Href   string `json:"href"`
	Source string `json:"source,omitempty"`
}

type ResolveLinkResponse struct {
	Kind    string `json:"kind"` // "task", "file", "web"
	Target  string `json:"target"`
	Source  string `json:"source,omitempty"`
	TaskID  string `json:"task_id,omitempty"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	EndLine int    `json:"end_line,omitempty"`
}

type Event struct {
	ID        uint64         `json:"id"`
	Type      string         `json:"type"`
	Timestamp string         `json:"timestamp"`
	TaskID    string         `json:"task_id,omitempty"`
	Status    string         `json:"status,omitempty"`
	Message   string         `json:"message,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}
