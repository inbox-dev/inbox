package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/inbox-dev/inbox/internal/lock"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	maxReplyBytes      = 8 << 20
	maxAttachmentBytes = 100 << 20
)

// Service implements Inbox Client Interface v1 directly against a workspace.
// Both the local HTTP/Unix server and `inbox api` CLI commands share it.
type Service struct {
	paths  workspace.Paths
	broker *Broker
}

func NewService(paths workspace.Paths, broker *Broker) *Service {
	return &Service{paths: paths, broker: broker}
}

func (s *Service) Workspace() (WorkspaceInfo, error) {
	cfg, cfgErr := settings.Load(s.paths)
	if cfgErr != nil {
		cfg = settings.Defaults()
	}
	lockPath := filepath.Join(s.paths.State(), "watcher.lock")
	running := false
	if _, statErr := os.Stat(lockPath); statErr == nil {
		if guard, lockErr := lock.Acquire(lockPath); lockErr != nil {
			running = lock.IsContended(lockErr)
		} else {
			_ = guard.Close()
		}
	}
	info := WorkspaceInfo{
		ProtocolVersion: ProtocolVersion,
		Root:            s.paths.Root,
		Language:        cfg.Language,
		WatcherRunning:  running,
		ConfigState:     "ok",
		DefaultExecutor: cfg.DefaultExecutor,
		DefaultProject:  cfg.DefaultProject,
		Projects:        cfg.Projects,
		Engines:         sortedKeys(cfg.Engines),
	}
	if !running {
		info.ConfigState = "stopped"
	}
	if raw, err := os.ReadFile(filepath.Join(s.paths.State(), "config-status.json")); err == nil {
		var status settings.ConfigStatus
		if json.Unmarshal(raw, &status) == nil {
			info.ConfigState = status.State
			info.ConfigMessage = status.Message
			info.ConfigUpdated = status.Updated
			if running && status.SourceHash != "" && settings.ConfigSourceHash(s.paths.Config()) != status.SourceHash {
				info.ConfigState = "pending"
			}
		}
	}
	if cfgErr != nil {
		info.ConfigState = "rejected"
		info.ConfigMessage = cfgErr.Error()
	}
	return info, nil
}

func (s *Service) Search(query, project string) ([]workspace.SearchMatch, error) {
	return workspace.Search(s.paths, query, project)
}

func (s *Service) ListProjects() ([]workspace.ProjectSummary, error) {
	return workspace.ListProjects(s.paths)
}

func (s *Service) loadTask(id string) (workspace.Task, error) {
	if !workspace.SafeID(id) {
		return workspace.Task{}, fmt.Errorf("%w: invalid task id %q", ErrInvalidInput, id)
	}
	taskDir := s.paths.Task(id)
	receiptPath := filepath.Join(taskDir, "receipt.md")
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return workspace.Task{}, fmt.Errorf("%w: task %s", ErrNotFound, id)
		}
		return workspace.Task{}, err
	}
	meta, err := workspace.ReadMeta(taskDir)
	if err != nil {
		meta = workspace.Meta{Fault: fmt.Sprintf("metadata unreadable: %v", err)}
	}
	status := workspace.Status(string(raw))
	if status == "" {
		status = "needs-you"
	}
	return workspace.Task{ID: id, Path: taskDir, Status: status, Meta: meta}, nil
}

func summarizeTask(t workspace.Task) TaskSummary {
	receiptPath := filepath.Join(t.Path, "receipt.md")
	var mtimeMs int64
	if info, err := os.Stat(receiptPath); err == nil {
		mtimeMs = info.ModTime().UnixMilli()
	}
	model := t.Meta.ActiveModel
	if model == "" {
		model = t.Meta.Model
	}
	effort := t.Meta.ActiveEffort
	if effort == "" {
		effort = t.Meta.Effort
	}
	return TaskSummary{
		ID:            t.ID,
		Title:         t.Meta.Title,
		Status:        t.Status,
		Project:       t.Meta.Project,
		Goal:          t.Meta.Goal,
		Parent:        t.Meta.Parent,
		Engine:        t.Meta.Engine,
		Model:         model,
		Effort:        effort,
		Round:         t.Meta.Round,
		ContextTokens: t.Meta.ContextTokens,
		ContextWindow: t.Meta.ContextWindow,
		Fault:         t.Meta.Fault,
		Updated:       t.Meta.Updated,
		MtimeMs:       mtimeMs,
		Usage:         t.Meta.Usage,
		Quota:         t.Meta.Quota,
		Paths: TaskPaths{
			Dir:         t.Path,
			Receipt:     receiptPath,
			Request:     filepath.Join(t.Path, "request.md"),
			Replies:     filepath.Join(t.Path, "replies.md"),
			Attachments: filepath.Join(t.Path, "attachments"),
			Scratch:     filepath.Join(t.Path, "scratch"),
			Progress:    filepath.Join(t.Path, ".run", "progress.log"),
		},
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
