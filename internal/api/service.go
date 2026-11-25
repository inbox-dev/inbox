package api

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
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
	lockPath := filepath.Join(s.paths.Root, ".state", "watcher.lock")
	running := false
	if _, statErr := os.Stat(lockPath); statErr == nil {
		if guard, lockErr := lock.Acquire(lockPath); lockErr != nil {
			running = true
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
	if raw, err := os.ReadFile(filepath.Join(s.paths.Root, ".state", "config-status.json")); err == nil {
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

func (s *Service) ListTasks(statusFilter string) ([]TaskSummary, error) {
	tasks, err := workspace.List(s.paths)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []TaskSummary{}, nil
		}
		return nil, err
	}
	out := make([]TaskSummary, 0, len(tasks))
	for _, t := range tasks {
		if statusFilter != "" && t.Status != statusFilter {
			continue
		}
		out = append(out, summarizeTask(t))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MtimeMs != out[j].MtimeMs {
			return out[i].MtimeMs > out[j].MtimeMs
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *Service) GetTask(id string) (TaskDetail, error) {
	t, err := s.loadTask(id)
	if err != nil {
		return TaskDetail{}, err
	}
	return TaskDetail{
		TaskSummary: summarizeTask(t),
		SessionID:   t.Meta.SessionID,
		Queued:      t.Meta.Queued,
		Pending:     t.Meta.Pending,
	}, nil
}

func (s *Service) GetReceipt(id string) (ReceiptView, error) {
	t, err := s.loadTask(id)
	if err != nil {
		return ReceiptView{}, err
	}
	receiptPath := filepath.Join(t.Path, "receipt.md")
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ReceiptView{}, fmt.Errorf("%w: receipt for %s", ErrNotFound, id)
		}
		return ReceiptView{}, err
	}
	info, err := os.Stat(receiptPath)
	if err != nil {
		return ReceiptView{}, err
	}
	text := string(raw)
	fm, body := workspace.ReadDocument(text)
	_, answer := workspace.SplitAnswer(body)
	status := fm["status"]
	if status == "" {
		status = "needs-you"
	}
	return ReceiptView{
		ID:          t.ID,
		Status:      status,
		Version:     sha256Hex(raw),
		Text:        text,
		Answer:      answer,
		Frontmatter: fm,
		Updated:     fm["updated"],
		MtimeMs:     info.ModTime().UnixMilli(),
	}, nil
}

func (s *Service) GetProgress(id string, tailLines int) (ProgressView, error) {
	if tailLines <= 0 {
		tailLines = 200
	}
	if tailLines > 5000 {
		tailLines = 5000
	}
	t, err := s.loadTask(id)
	if err != nil {
		return ProgressView{}, err
	}
	file := filepath.Join(t.Path, ".run", "progress.log")
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return ProgressView{ID: t.ID, Lines: []string{}}, nil
	}
	if err != nil {
		return ProgressView{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ProgressView{}, fmt.Errorf("%w: invalid progress log", ErrInvalidInput)
	}
	text, lines, truncated, err := tailFile(file, tailLines)
	if err != nil {
		return ProgressView{}, err
	}
	return ProgressView{ID: t.ID, Text: text, Lines: lines, Truncated: truncated}, nil
}

func (s *Service) SubmitTask(req SubmitTaskRequest) (SubmitTaskResponse, error) {
	body := strings.TrimSpace(req.Text)
	if body == "" {
		return SubmitTaskResponse{}, fmt.Errorf("%w: empty task text", ErrInvalidInput)
	}
	if len(body) > maxReplyBytes {
		return SubmitTaskResponse{}, fmt.Errorf("%w: request exceeds 8 MiB", ErrTooLarge)
	}
	if err := s.paths.Ensure(); err != nil {
		return SubmitTaskResponse{}, err
	}
	id := strings.TrimSpace(req.ID)
	if id != "" && !workspace.SafeID(id) {
		return SubmitTaskResponse{}, fmt.Errorf("%w: invalid task id %q", ErrInvalidInput, id)
	}
	submissionID := randomHex(12)
	inboxDir := filepath.Join(s.paths.Root, "inbox")
	var assetDir string
	if len(req.Attachments) > 0 {
		assetDir = filepath.Join(inboxDir, ".api-assets", submissionID)
		if err := os.MkdirAll(assetDir, 0700); err != nil {
			return SubmitTaskResponse{}, err
		}
		var links []string
		for _, att := range req.Attachments {
			saved, err := writeAttachmentToDir(assetDir, inboxDir, att)
			if err != nil {
				_ = os.RemoveAll(assetDir)
				return SubmitTaskResponse{}, err
			}
			links = append(links, saved.Markdown)
		}
		body += "\n\n## Attachments\n" + strings.Join(links, "\n")
	}
	fields := map[string]string{}
	if id != "" {
		fields["id"] = id
	}
	if v := strings.TrimSpace(req.Project); v != "" {
		fields["project"] = v
	}
	if v := strings.TrimSpace(req.Goal); v != "" {
		fields["goal"] = v
	}
	if v := strings.TrimSpace(req.Engine); v != "" {
		fields["engine"] = v
	}
	if v := strings.TrimSpace(req.Model); v != "" {
		fields["model"] = v
	}
	if v := strings.TrimSpace(req.Plugin); v != "" {
		fields["plugin"] = v
	}
	content := body + "\n"
	if len(fields) > 0 {
		content = workspace.Document(fields, content)
	}
	file := filepath.Join(inboxDir, fmt.Sprintf("request-%s.md", submissionID))
	if err := workspace.AtomicWrite(file, []byte(content), 0600); err != nil {
		if assetDir != "" {
			_ = os.RemoveAll(assetDir)
		}
		return SubmitTaskResponse{}, err
	}
	s.broker.Emit("task.submitted", id, "queued", "Task submitted to inbox", map[string]any{"path": file})
	return SubmitTaskResponse{ID: submissionID, Path: file, State: "written"}, nil
}

func (s *Service) SubmitReply(id string, req SubmitReplyRequest) (SubmitReplyResponse, error) {
	answer := strings.TrimSpace(req.Text)
	if answer == "" {
		return SubmitReplyResponse{}, fmt.Errorf("%w: reply is empty", ErrInvalidInput)
	}
	if len(answer) > maxReplyBytes {
		return SubmitReplyResponse{}, fmt.Errorf("%w: reply exceeds 8 MiB", ErrTooLarge)
	}
	t, err := s.loadTask(id)
	if err != nil {
		return SubmitReplyResponse{}, err
	}
	receiptPath := filepath.Join(t.Path, "receipt.md")
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		return SubmitReplyResponse{}, err
	}
	if req.ExpectedVersion != "" {
		currentVersion := sha256Hex(raw)
		if currentVersion != req.ExpectedVersion {
			return SubmitReplyResponse{}, fmt.Errorf("%w: receipt changed since last read", ErrConflict)
		}
		_, existingAnswer := workspace.SplitAnswer(string(raw))
		if strings.TrimSpace(existingAnswer) != "" {
			return SubmitReplyResponse{}, fmt.Errorf("%w: receipt already has an unsent reply", ErrConflict)
		}
	}
	replyHash := sha256Hex([]byte(answer))
	queuePath := filepath.Join(t.Path, ".run", "reply-inbox", replyHash+".md")
	_, statErr := os.Lstat(queuePath)
	duplicate := statErr == nil
	if err := workspace.QueueReply(t.Path, answer); err != nil {
		return SubmitReplyResponse{}, err
	}
	if !duplicate {
		s.broker.Emit("reply.queued", t.ID, t.Status, "Reply queued", map[string]any{"reply_id": replyHash})
	}
	return SubmitReplyResponse{ID: replyHash, TaskID: t.ID, State: "queued", Duplicate: duplicate}, nil
}

func (s *Service) PerformAction(id string, req ActionRequest) (SubmitReplyResponse, error) {
	action := strings.TrimSpace(req.Action)
	switch action {
	case "stop", "later", "now", "close", "restore":
	default:
		return SubmitReplyResponse{}, fmt.Errorf("%w: unsupported action %q", ErrInvalidInput, action)
	}
	return s.SubmitReply(id, SubmitReplyRequest{
		Text:            action,
		ExpectedVersion: req.ExpectedVersion,
	})
}

func (s *Service) CreateAttachment(taskID string, req AttachmentInput) (AttachmentResponse, error) {
	if err := s.paths.Ensure(); err != nil {
		return AttachmentResponse{}, err
	}
	var dir, sourceDir string
	if taskID == "" || taskID == "new" {
		dir = filepath.Join(s.paths.Root, "inbox", ".attachments")
		sourceDir = s.paths.Root
	} else {
		t, err := s.loadTask(taskID)
		if err != nil {
			return AttachmentResponse{}, err
		}
		dir = filepath.Join(t.Path, "attachments")
		sourceDir = t.Path
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return AttachmentResponse{}, err
	}
	return writeAttachmentToDir(dir, sourceDir, req)
}

var (
	anchorLineRE = regexp.MustCompile(`^L([1-9]\d*)(?:-L([1-9]\d*))?$`)
	suffixLineRE = regexp.MustCompile(`:([1-9]\d*)(?::([1-9]\d*))?$`)
	schemeRE     = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
)

func (s *Service) ResolveLink(req ResolveLinkRequest) (ResolveLinkResponse, error) {
	href := strings.TrimSpace(req.Href)
	if href == "" {
		return ResolveLinkResponse{}, fmt.Errorf("%w: empty link", ErrInvalidInput)
	}
	if strings.HasPrefix(strings.ToLower(href), "http://") || strings.HasPrefix(strings.ToLower(href), "https://") {
		if _, err := url.ParseRequestURI(href); err != nil {
			return ResolveLinkResponse{}, fmt.Errorf("%w: invalid web URL", ErrInvalidInput)
		}
		return ResolveLinkResponse{Kind: "web", Target: href, Source: req.Source}, nil
	}
	dest, frag, _ := strings.Cut(href, "#")
	var line, col, endLine int
	if m := anchorLineRE.FindStringSubmatch(frag); m != nil {
		line, _ = strconv.Atoi(m[1])
		if m[2] != "" {
			endLine, _ = strconv.Atoi(m[2])
			if endLine < line {
				return ResolveLinkResponse{}, fmt.Errorf("%w: invalid line range", ErrInvalidInput)
			}
		}
	}
	if m := suffixLineRE.FindStringSubmatchIndex(dest); m != nil {
		sub := suffixLineRE.FindStringSubmatch(dest)
		dest = dest[:m[0]]
		if line == 0 {
			line, _ = strconv.Atoi(sub[1])
		}
		if sub[2] != "" {
			col, _ = strconv.Atoi(sub[2])
		}
	}
	source := strings.TrimSpace(req.Source)
	if strings.HasPrefix(strings.ToLower(source), "file:") {
		p, err := fileURIToPath(source)
		if err != nil {
			return ResolveLinkResponse{}, err
		}
		source = p
	}
	var target string
	if strings.HasPrefix(strings.ToLower(dest), "file:") {
		p, err := fileURIToPath(dest)
		if err != nil {
			return ResolveLinkResponse{}, err
		}
		target = p
	} else {
		if !filepath.IsAbs(dest) && schemeRE.MatchString(dest) {
			return ResolveLinkResponse{}, fmt.Errorf("%w: unsupported link scheme", ErrInvalidInput)
		}
		if strings.HasPrefix(dest, "//") {
			return ResolveLinkResponse{}, fmt.Errorf("%w: unsupported network path", ErrInvalidInput)
		}
		decoded, err := url.PathUnescape(dest)
		if err != nil || strings.ContainsRune(decoded, '\x00') {
			return ResolveLinkResponse{}, fmt.Errorf("%w: invalid link encoding", ErrInvalidInput)
		}
		decoded = strings.NewReplacer(`\(`, "(", `\)`, ")", `\ `, " ").Replace(decoded)
		if filepath.IsAbs(decoded) {
			target = filepath.Clean(decoded)
		} else {
			if source == "" || !filepath.IsAbs(source) {
				return ResolveLinkResponse{}, fmt.Errorf("%w: relative link requires absolute source", ErrInvalidInput)
			}
			if decoded == "" {
				target = source
			} else {
				target = filepath.Clean(filepath.Join(filepath.Dir(source), filepath.FromSlash(decoded)))
			}
		}
	}
	physical, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ResolveLinkResponse{}, fmt.Errorf("%w: %s", ErrNotFound, target)
		}
		return ResolveLinkResponse{}, err
	}
	if taskID := s.taskIDForReceipt(physical); taskID != "" {
		return ResolveLinkResponse{
			Kind: "task", Target: physical, Source: source,
			TaskID: taskID, Line: line, Column: col, EndLine: endLine,
		}, nil
	}
	return ResolveLinkResponse{
		Kind: "file", Target: physical, Source: source,
		Line: line, Column: col, EndLine: endLine,
	}, nil
}

func (s *Service) Search(query, project string) ([]workspace.SearchMatch, error) {
	return workspace.Search(s.paths, query, project)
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

func (s *Service) taskIDForReceipt(physical string) string {
	rootReal, err := filepath.EvalSymlinks(s.paths.Root)
	if err != nil {
		rootReal = s.paths.Root
	}
	rel, err := filepath.Rel(filepath.Join(rootReal, "tasks"), physical)
	if err != nil {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) == 2 && workspace.SafeID(parts[0]) && parts[1] == "receipt.md" {
		return parts[0]
	}
	return ""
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
		ID:      t.ID,
		Title:   t.Meta.Title,
		Status:  t.Status,
		Project: t.Meta.Project,
		Goal:    t.Meta.Goal,
		Engine:  t.Meta.Engine,
		Model:   model,
		Effort:  effort,
		Round:   t.Meta.Round,
		Fault:   t.Meta.Fault,
		Updated: t.Meta.Updated,
		MtimeMs: mtimeMs,
		Usage:   t.Meta.Usage,
		Quota:   t.Meta.Quota,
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

func writeAttachmentToDir(dir, sourceDir string, req AttachmentInput) (AttachmentResponse, error) {
	var data []byte
	var err error
	name := strings.TrimSpace(req.Name)
	if req.SourcePath != "" {
		if !filepath.IsAbs(req.SourcePath) {
			return AttachmentResponse{}, fmt.Errorf("%w: source_path must be absolute", ErrInvalidInput)
		}
		info, statErr := os.Stat(req.SourcePath)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return AttachmentResponse{}, fmt.Errorf("%w: %s", ErrNotFound, req.SourcePath)
			}
			return AttachmentResponse{}, statErr
		}
		if !info.Mode().IsRegular() {
			return AttachmentResponse{}, fmt.Errorf("%w: attachment source is not a regular file", ErrInvalidInput)
		}
		if info.Size() > maxAttachmentBytes {
			return AttachmentResponse{}, fmt.Errorf("%w: attachment exceeds 100 MiB", ErrTooLarge)
		}
		data, err = os.ReadFile(req.SourcePath)
		if err != nil {
			return AttachmentResponse{}, err
		}
		if name == "" {
			name = filepath.Base(req.SourcePath)
		}
	} else {
		data, err = base64.StdEncoding.DecodeString(req.ContentBase64)
		if err != nil {
			return AttachmentResponse{}, fmt.Errorf("%w: invalid base64 content", ErrInvalidInput)
		}
		if len(data) > maxAttachmentBytes {
			return AttachmentResponse{}, fmt.Errorf("%w: attachment exceeds 100 MiB", ErrTooLarge)
		}
	}
	cleanName := sanitizeDisplayFilename(name)
	storedName := sanitizeStoredFilename(cleanName)
	file := filepath.Join(dir, randomHex(8)+"-"+storedName)
	if err := workspace.AtomicWrite(file, data, 0600); err != nil {
		return AttachmentResponse{}, err
	}
	rel, err := filepath.Rel(sourceDir, file)
	if err != nil {
		return AttachmentResponse{}, err
	}
	relSlash := filepath.ToSlash(rel)
	encoded := (&url.URL{Path: relSlash}).String()
	encoded = strings.NewReplacer("(", "%28", ")", "%29").Replace(encoded)
	label := strings.NewReplacer("[", `\[`, "]", `\]`, `\`, `\\`).Replace(cleanName)
	prefix := ""
	if isImageFilename(cleanName) {
		prefix = "!"
	}
	return AttachmentResponse{
		Path:         file,
		RelativePath: relSlash,
		Markdown:     fmt.Sprintf("%s[%s](%s)", prefix, label, encoded),
	}, nil
}

func sanitizeDisplayFilename(raw string) string {
	base := filepath.Base(strings.ReplaceAll(raw, `\`, "/"))
	var b strings.Builder
	for _, r := range base {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteByte('-')
		} else {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 160 {
		out = out[len(out)-160:]
	}
	if out == "" || out == "." || out == ".." {
		return "attachment.bin"
	}
	return out
}

func sanitizeStoredFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || out == "." || out == ".." {
		return "attachment.bin"
	}
	return out
}

func isImageFilename(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return true
	}
	return false
}

func fileURIToPath(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || strings.ToLower(u.Scheme) != "file" || (u.Host != "" && u.Host != "localhost") {
		return "", fmt.Errorf("%w: invalid file URI", ErrInvalidInput)
	}
	p, err := url.PathUnescape(u.Path)
	if err != nil {
		return "", fmt.Errorf("%w: invalid file URI path", ErrInvalidInput)
	}
	return filepath.Clean(filepath.FromSlash(p)), nil
}

func tailFile(path string, maxLines int) (string, []string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, false, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return "", nil, false, err
	}
	size := stat.Size()
	if size == 0 {
		return "", []string{}, false, nil
	}
	const chunkSize int64 = 16 * 1024
	offset := size
	newlines := 0
	var chunks [][]byte
	for offset > 0 && newlines <= maxLines {
		readLen := chunkSize
		if offset < readLen {
			readLen = offset
		}
		offset -= readLen
		buf := make([]byte, readLen)
		n, readErr := f.ReadAt(buf, offset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", nil, false, readErr
		}
		buf = buf[:n]
		newlines += bytes.Count(buf, []byte{'\n'})
		chunks = append(chunks, buf)
	}
	for i, j := 0, len(chunks)-1; i < j; i, j = i+1, j-1 {
		chunks[i], chunks[j] = chunks[j], chunks[i]
	}
	joined := string(bytes.Join(chunks, nil))
	trailing := strings.HasSuffix(joined, "\n")
	rawLines := strings.Split(strings.ReplaceAll(joined, "\r\n", "\n"), "\n")
	if trailing && len(rawLines) > 0 {
		rawLines = rawLines[:len(rawLines)-1]
	}
	truncated := offset > 0 || len(rawLines) > maxLines
	if len(rawLines) > maxLines {
		rawLines = rawLines[len(rawLines)-maxLines:]
	}
	text := strings.Join(rawLines, "\n")
	if trailing && text != "" {
		text += "\n"
	}
	return text, rawLines, truncated, nil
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
