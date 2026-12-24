package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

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
	case "stop", "later", "now", "close", "keep", "idea", "pin", "restore":
	default:
		return SubmitReplyResponse{}, fmt.Errorf("%w: unsupported action %q", ErrInvalidInput, action)
	}
	return s.SubmitReply(id, SubmitReplyRequest{
		Text:            action,
		ExpectedVersion: req.ExpectedVersion,
	})
}
