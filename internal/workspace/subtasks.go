package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SubtaskRef records a child task spawned under a parent task without racing on session.json.
type SubtaskRef struct {
	ID          string `json:"id"`
	CreatedAt   string `json:"created_at,omitempty"`
	CollectedAt string `json:"collected_at,omitempty"`
}

func subtasksIndexPath(parentTaskDir string) string {
	return filepath.Join(parentTaskDir, ".run", "subtasks.jsonl")
}

// RecordSubtask appends childID to parentTaskDir/.run/subtasks.jsonl using an
// atomic O_APPEND write so concurrent subtask spawns and daemon intake never
// overwrite each other's entries. ReadSubtasks deduplicates on read.
func RecordSubtask(parentTaskDir, childID string) error {
	if !SafeID(childID) {
		return fmt.Errorf("invalid subtask id %q", childID)
	}
	if filepath.Base(filepath.Clean(parentTaskDir)) == childID {
		return fmt.Errorf("subtask %q cannot be its own parent", childID)
	}
	if _, err := os.Stat(parentTaskDir); err != nil {
		return err
	}
	existing, err := ReadSubtasks(parentTaskDir)
	if err != nil {
		return err
	}
	for _, ref := range existing {
		if ref.ID == childID {
			return nil
		}
	}
	line, err := json.Marshal(SubtaskRef{ID: childID, CreatedAt: time.Now().Format(time.RFC3339)})
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Join(parentTaskDir, ".run"), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(subtasksIndexPath(parentTaskDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(line); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	InvalidateTaskCache(parentTaskDir)
	return nil
}

// ReadSubtasks returns the recorded child tasks of parentTaskDir in creation order.
func ReadSubtasks(parentTaskDir string) ([]SubtaskRef, error) {
	data, err := os.ReadFile(subtasksIndexPath(parentTaskDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	index := map[string]int{}
	var out []SubtaskRef
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ref SubtaskRef
		if json.Unmarshal([]byte(line), &ref) != nil || !SafeID(ref.ID) {
			continue
		}
		if pos, seen := index[ref.ID]; seen {
			if ref.CollectedAt != "" {
				out[pos].CollectedAt = ref.CollectedAt
			}
			continue
		}
		index[ref.ID] = len(out)
		out = append(out, ref)
	}
	return out, nil
}

// MarkSubtasksCollected appends collection timestamps for childIDs to
// parentTaskDir/.run/subtasks.jsonl so subsequent `subtask wait --parent` calls
// skip already-collected subtasks even when subtasks auto-archive on completion.
func MarkSubtasksCollected(parentTaskDir string, childIDs []string) error {
	if len(childIDs) == 0 {
		return nil
	}
	if _, err := os.Stat(parentTaskDir); err != nil {
		return err
	}
	existing, err := ReadSubtasks(parentTaskDir)
	if err != nil {
		return err
	}
	collected := map[string]bool{}
	for _, ref := range existing {
		if ref.CollectedAt != "" {
			collected[ref.ID] = true
		}
	}
	parentID := filepath.Base(filepath.Clean(parentTaskDir))
	now := time.Now().Format(time.RFC3339)
	var buf []byte
	for _, id := range childIDs {
		if !SafeID(id) || id == parentID || collected[id] {
			continue
		}
		collected[id] = true
		line, err := json.Marshal(SubtaskRef{ID: id, CollectedAt: now})
		if err != nil {
			return err
		}
		buf = append(buf, line...)
		buf = append(buf, '\n')
	}
	if len(buf) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(parentTaskDir, ".run"), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(subtasksIndexPath(parentTaskDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(buf); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	InvalidateTaskCache(parentTaskDir)
	return nil
}
