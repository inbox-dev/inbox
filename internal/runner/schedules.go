package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type schedulePending struct {
	Stamp string `json:"stamp"`
	Title string `json:"title"`
	Raw   string `json:"raw"`
}

const scheduleLookback = 2 * time.Hour

func (s *Service) schedules(ctx context.Context, cfg settings.Config) error {
	dir := filepath.Join(s.paths.Root, "settings", "schedules")
	pendingDir := filepath.Join(s.paths.Root, ".state", "schedule-pending")
	names := map[string]bool{}
	var failures []error
	for _, source := range []struct {
		path, suffix string
	}{{dir, ".md"}, {pendingDir, ".json"}} {
		entries, err := os.ReadDir(source.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("read schedules %s: %w", source.path, err))
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), source.suffix) {
				names[strings.TrimSuffix(entry.Name(), source.suffix)] = true
			}
		}
	}
	keys := make([]string, 0, len(names))
	for key := range names {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	now := time.Now().Truncate(time.Minute)
	for _, key := range keys {
		if err := s.schedule(ctx, cfg, dir, pendingDir, key, now); err != nil {
			failures = append(failures, fmt.Errorf("schedule %s: %w", key, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) schedule(ctx context.Context, cfg settings.Config, dir, pendingDir, key string, now time.Time) error {
	source := filepath.Join(dir, key+".md")
	raw, err := os.ReadFile(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	fields, _ := workspace.ReadDocument(string(raw))
	if schedulePaused(fields) {
		return nil
	}
	pendingPath := filepath.Join(pendingDir, key+".json")
	if !plugins.ScheduleAllowed(cfg, plugins.Knowledge) {
		knowledge := fields["plugin"] == "knowledge"
		if data, err := os.ReadFile(pendingPath); err == nil {
			var pending schedulePending
			if err := json.Unmarshal(data, &pending); err != nil {
				return err
			}
			pendingFields, _ := workspace.ReadDocument(pending.Raw)
			knowledge = knowledge || pendingFields["plugin"] == "knowledge"
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if knowledge {
			if err := os.Remove(pendingPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			slog.Info("knowledge schedule disabled", "schedule", key)
			return nil
		}
	}
	statePath := filepath.Join(s.paths.Root, ".state", "schedule-"+key+".txt")
	old, err := os.ReadFile(statePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var pending schedulePending
	data, err := os.ReadFile(pendingPath)
	if err == nil {
		if err := json.Unmarshal(data, &pending); err != nil {
			return fmt.Errorf("read pending: %w", err)
		}
		if pending.Stamp == "" || pending.Title == "" || pending.Raw == "" {
			return fmt.Errorf("incomplete pending record")
		}
		if string(old) == pending.Stamp {
			return os.Remove(pendingPath)
		}
		slog.Info("schedule retry pending", "schedule", key, "stamp", pending.Stamp)
	} else if errors.Is(err, os.ErrNotExist) {
		expr := fields["schedule"]
		if expr == "" {
			return nil
		}
		due, err := latestScheduleDue(expr, now, string(old))
		if err != nil {
			return err
		}
		if due.IsZero() {
			return nil
		}
		stamp := due.Format("2006-01-02 15:04")
		busy, err := s.scheduleBusy(key)
		if err != nil {
			return err
		}
		if busy {
			if err := workspace.AtomicWrite(statePath, []byte(stamp), 0600); err != nil {
				return err
			}
			slog.Info("schedule evaluated", "schedule", key, "stamp", stamp, "busy", true)
			return nil
		}
		// shortcut: coalesce intervals behind one pending occurrence; add a queue if every interval must run.
		pending = schedulePending{Stamp: stamp, Title: scheduleTitle(fields["id"], key, due), Raw: string(raw)}
		if err := os.MkdirAll(pendingDir, 0700); err != nil {
			return err
		}
		data, err := json.Marshal(pending)
		if err != nil {
			return err
		}
		if err := workspace.AtomicWrite(pendingPath, data, 0600); err != nil {
			return err
		}
		slog.Info("schedule pending saved", "schedule", key, "stamp", stamp)
	} else {
		return err
	}
	busy, err := s.scheduleBusy(key)
	if err != nil {
		return err
	}
	if busy {
		return nil
	}
	if err := s.create(ctx, cfg, pending.Title, pending.Raw, key, source, pending.Stamp); err != nil {
		return fmt.Errorf("dispatch pending %s: %w", pending.Stamp, err)
	}
	if err := workspace.AtomicWrite(statePath, []byte(pending.Stamp), 0600); err != nil {
		return err
	}
	if err := os.Remove(pendingPath); err != nil {
		return err
	}
	slog.Info("schedule dispatched", "schedule", key, "stamp", pending.Stamp)
	return nil
}

func latestScheduleDue(expr string, now time.Time, last string) (time.Time, error) {
	floor := now.Add(-scheduleLookback)
	if parsed, err := time.ParseInLocation("2006-01-02 15:04", last, now.Location()); err == nil && parsed.After(floor) {
		floor = parsed
	}
	for candidate := now; candidate.After(floor); candidate = candidate.Add(-time.Minute) {
		match, err := cronMatch(expr, candidate)
		if err != nil {
			return time.Time{}, err
		}
		if match {
			return candidate, nil
		}
	}
	// Validate even when the saved occurrence is already the current minute.
	_, err := cronMatch(expr, now)
	return time.Time{}, err
}

func scheduleTitle(pattern, key string, due time.Time) string {
	if strings.TrimSpace(pattern) == "" {
		pattern = key + "-{MMDD}-{HHMM}"
	}
	replacer := strings.NewReplacer("{MMDD}", due.Format("0102"), "{HHMM}", due.Format("1504"), "{YYYYMMDD}", due.Format("20060102"))
	return replacer.Replace(pattern)
}

func schedulePaused(fields map[string]string) bool {
	return strings.EqualFold(strings.TrimSpace(fields["paused"]), "true") ||
		strings.EqualFold(strings.TrimSpace(fields["enabled"]), "false")
}

func (s *Service) scheduleBusy(key string) (bool, error) {
	tasks, err := workspace.List(s.paths)
	if err != nil {
		return false, err
	}
	for _, task := range tasks {
		if task.Meta.Schedule == key && task.Status == "running" {
			return true, nil
		}
	}
	return false, nil
}
