package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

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
	inboxDir := s.paths.Queue()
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
	if v := strings.TrimSpace(req.Parent); v != "" {
		if !workspace.SafeID(v) {
			return SubmitTaskResponse{}, fmt.Errorf("%w: invalid parent task id %q", ErrInvalidInput, v)
		}
		fields["parent"] = v
	}
	if v := strings.TrimSpace(req.Engine); v != "" {
		fields["engine"] = v
	}
	if v := strings.TrimSpace(req.Model); v != "" {
		fields["model"] = v
	}
	if v := strings.TrimSpace(req.Effort); v != "" {
		fields["effort"] = v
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
