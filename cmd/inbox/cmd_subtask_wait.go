package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func waitForSubtasks(p workspace.Paths, ids []string, archive bool, timeout, poll time.Duration) (map[string]subtaskWaitResult, error) {
	if poll < 50*time.Millisecond {
		poll = 50 * time.Millisecond
	}
	started := time.Now()
	var deadline time.Time
	if timeout > 0 {
		deadline = started.Add(timeout)
	}
	results := make(map[string]subtaskWaitResult, len(ids))
	for len(results) < len(ids) {
		for _, id := range ids {
			if _, done := results[id]; done {
				continue
			}
			res, ready, err := pollSubtaskResult(p, id, archive, started)
			if err != nil {
				return nil, err
			}
			if ready {
				results[id] = res
			}
		}
		if len(results) >= len(ids) {
			break
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			var pending []string
			for _, id := range ids {
				if _, ok := results[id]; !ok {
					pending = append(pending, id)
				}
			}
			return nil, fmt.Errorf("timed out waiting for subtask(s): %s", strings.Join(pending, ", "))
		}
		time.Sleep(poll)
	}
	return results, nil
}

func pollSubtaskResult(p workspace.Paths, id string, archive bool, started time.Time) (subtaskWaitResult, bool, error) {
	const missingGrace = 10 * time.Second
	taskDir := p.Task(id)
	receiptPath := filepath.Join(taskDir, "receipt.md")
	raw, err := os.ReadFile(receiptPath)
	if errors.Is(err, os.ErrNotExist) {
		if _, qerr := os.Stat(filepath.Join(p.Queue(), id+".md")); errors.Is(qerr, os.ErrNotExist) && time.Since(started) > missingGrace {
			return subtaskWaitResult{}, false, fmt.Errorf("subtask %q not found in queue or tasks", id)
		}
		return subtaskWaitResult{}, false, nil
	}
	if err != nil {
		return subtaskWaitResult{}, false, err
	}
	status := workspace.Status(string(raw))
	if status == "" || status == "running" {
		return subtaskWaitResult{}, false, nil
	}
	meta, _ := workspace.ReadMeta(taskDir)
	// Wait until the executor has handed back cleanly or exited so we never read a partial receipt.
	if meta.PID != 0 && !meta.HandedBack {
		return subtaskWaitResult{}, false, nil
	}
	res := buildSubtaskResult(id, receiptPath, status, string(raw), meta)
	if archive && status == "review" && meta.Fault == "" {
		if queued, qerr := queueSubtaskClose(taskDir); qerr == nil && queued {
			res.Archived = true
		}
	} else if status == "closed" {
		res.Archived = true
	}
	return res, true, nil
}

func markWaitedSubtasksCollected(p workspace.Paths, fallbackParent string, results []subtaskWaitResult) {
	byParent := map[string][]string{}
	for _, r := range results {
		parent := strings.TrimSpace(r.Parent)
		if parent == "" {
			parent = strings.TrimSpace(fallbackParent)
		}
		if workspace.SafeID(parent) {
			byParent[parent] = append(byParent[parent], r.ID)
		}
	}
	for parent, childIDs := range byParent {
		_ = workspace.MarkSubtasksCollected(p.Task(parent), childIDs)
	}
}
