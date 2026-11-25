package runner

import (
	"errors"
	"fmt"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *Service) sweepScratch(task string, cfg settings.Config, meta workspace.Meta) error {
	when, err := time.Parse(time.RFC3339, meta.Updated)
	if err != nil {
		return nil
	}
	if time.Since(when) < time.Duration(cfg.ScratchDays)*24*time.Hour {
		return nil
	}
	scratch := filepath.Join(task, "scratch")
	info, err := os.Lstat(scratch)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("scratch is not an owned directory")
	}
	if err := os.RemoveAll(scratch); err != nil {
		return err
	}
	slog.Info("scratch cleaned", "task", filepath.Base(task))
	return nil
}

func parseTaskTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func closedTaskUpdatedTime(task string, meta workspace.Meta) (time.Time, bool) {
	if when, ok := parseTaskTimestamp(meta.Updated); ok {
		return when, true
	}
	raw, err := os.ReadFile(filepath.Join(task, "receipt.md"))
	if err != nil {
		return time.Time{}, false
	}
	fields, _ := workspace.ReadDocument(string(raw))
	return parseTaskTimestamp(fields["updated"])
}

func removeOwnedRegularFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, nil
}

// sweepClosedStreams removes bulky raw JSONL streams from closed tasks once
// they are past the retention window while preserving human-readable
// progress.log, chat.md, session.json, and archived round receipts.
func (s *Service) sweepClosedStreams(task string, cfg settings.Config, meta workspace.Meta) error {
	retention := time.Duration(cfg.ScratchDays) * 24 * time.Hour
	if when, ok := parseTaskTimestamp(meta.Updated); ok && time.Since(when) < retention {
		return nil
	}
	runDir := filepath.Join(task, ".run")
	var candidates []string
	for _, name := range []string{"stream.jsonl", "raw.jsonl"} {
		p := filepath.Join(runDir, name)
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			candidates = append(candidates, p)
		}
	}
	roundsDir := filepath.Join(runDir, "rounds")
	if entries, err := os.ReadDir(roundsDir); err == nil {
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), "-stream.jsonl") {
				p := filepath.Join(roundsDir, entry.Name())
				if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
					candidates = append(candidates, p)
				}
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	when, ok := closedTaskUpdatedTime(task, meta)
	if !ok || time.Since(when) < retention {
		return nil
	}
	removed := 0
	for _, p := range candidates {
		didRemove, err := removeOwnedRegularFile(p)
		if err != nil {
			return err
		}
		if didRemove {
			removed++
		}
	}
	if removed > 0 {
		slog.Info("closed task raw streams cleaned", "task", filepath.Base(task), "files", removed)
	}
	return nil
}
