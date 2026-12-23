package runner

import (
	"context"
	"errors"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// peer delivers a bounded message only after the source task explicitly
// mentioned the destination. Rejected and delivered messages remain auditable.
const (
	peerMessagePrefix = "\x1eBOX_PEER\x1f"
	peerMessageEnd    = "\x1eEND_PEER\x1f"
)

func (s *Service) peer(ctx context.Context, cfg settings.Config, tasks []workspace.Task, lazyIndex func() map[string]*workspace.Task, skipped []bool) error {
	for i := range tasks {
		if i < len(skipped) && skipped[i] {
			continue
		}
		source := tasks[i]
		dir := filepath.Join(source.Path, ".run", "say")
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := s.deliverPeerDir(ctx, cfg, source, dir, entries, lazyIndex()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) deliverPeerDir(ctx context.Context, cfg settings.Config, source workspace.Task, dir string, entries []os.DirEntry, byID map[string]*workspace.Task) error {
	request, _ := os.ReadFile(filepath.Join(source.Path, "request.md"))
	replies, _ := os.ReadFile(filepath.Join(source.Path, "replies.md"))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		targetID := strings.TrimSuffix(entry.Name(), ".md")
		file := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(file)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := s.deliverPeerFile(ctx, cfg, source, targetID, file, entry.Name(), info.Size(), string(request)+"\n"+string(replies), byID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) deliverPeerFile(ctx context.Context, cfg settings.Config, source workspace.Task, targetID, file, fileName string, size int64, contextText string, byID map[string]*workspace.Task) error {
	target, found := byID[targetID]
	sentDir := filepath.Join(source.Path, ".run", "sent")
	mention := regexp.MustCompile(`(^|[^A-Za-z0-9_-])@` + regexp.QuoteMeta(targetID) + `([^A-Za-z0-9_-]|$)`)
	approved := mention.MatchString(contextText)
	const limit = int64(20000)
	rejected := !workspace.SafeID(targetID) || !found || target.Status == "closed" || !approved || size > limit
	prior, _ := os.ReadDir(sentDir)
	count := 0
	for _, e := range prior {
		if strings.HasPrefix(e.Name(), targetID+"-") {
			count++
		}
	}
	if count >= 6 {
		rejected = true
	}
	if rejected {
		if err := os.MkdirAll(filepath.Join(source.Path, ".run", "rejected"), 0700); err != nil {
			return err
		}
		_ = os.Rename(file, filepath.Join(source.Path, ".run", "rejected", fileName))
		slog.Warn("peer message rejected", "source", source.ID, "target", targetID)
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	message := strings.TrimSpace(string(data))
	if message == "" {
		_ = os.Remove(file)
		return nil
	}
	meta, err := workspace.ReadMeta(target.Path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	active := s.active[targetID]
	s.mu.Unlock()
	if active != nil && meta.Pending != "" {
		slog.Info("peer message waiting for user reply", "source", source.ID, "target", targetID)
		return nil
	}
	if err := writeChatEntry(target.Path, "peer "+source.ID, message); err != nil {
		return err
	}
	if active != nil {
		meta.Pending = peerMessagePrefix + "Message from @" + source.ID + ":\n" + message + peerMessageEnd
		if err := workspace.WriteMeta(target.Path, meta); err != nil {
			return err
		}
		s.interrupt(targetID)
	} else if err := s.start(ctx, cfg, target.Path, peerMessagePrefix+"Message from @"+source.ID+":\n"+message+peerMessageEnd, true); err != nil {
		return err
	}
	if err := os.MkdirAll(sentDir, 0700); err != nil {
		return err
	}
	archive := filepath.Join(sentDir, targetID+"-"+strconv.Itoa(count+1)+".md")
	if err := os.Rename(file, archive); err != nil {
		return err
	}
	slog.Info("peer message delivered", "source", source.ID, "target", targetID, "count", count+1)
	return nil
}
