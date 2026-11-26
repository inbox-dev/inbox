package dreaming

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

type CommitOptions struct {
	BatchJSON    string
	Message      string
	Files        []string
	ProcessedIDs []string
}

type CommitResult struct {
	OK              bool     `json:"ok"`
	Stage           string   `json:"stage,omitempty"`
	Errors          []string `json:"errors,omitempty"`
	KnowledgeCommit string   `json:"knowledge_commit,omitempty"`
	StatePath       string   `json:"state_path,omitempty"`
	SourcesUpdated  int      `json:"sources_updated"`
	TotalSources    int      `json:"total_sources"`
}

// Commit validates the knowledge directory, optionally commits changes if it is a
// git repository, and atomically updates .inbox/state/dreaming-state.json.
func Commit(p workspace.Paths, opts Options, co CommitOptions) (CommitResult, error) {
	knowDir := filepath.Join(p.Root, opts.KnowledgeRel)
	statePath := filepath.Join(p.Root, opts.StateRel)

	val := Validate(p, opts, false, true)
	if !val.OK {
		return CommitResult{OK: false, Stage: "validate", Errors: val.Errors}, fmt.Errorf("validation failed: %s", strings.Join(val.Errors, "; "))
	}

	committedSHA := ""
	if gitOK, _ := verifyKnowledgeGitRoot(knowDir); gitOK {
		if val.DirtyCount > 0 {
			addArgs := []string{"add", "-A"}
			if len(co.Files) > 0 {
				addArgs = append([]string{"add", "--"}, co.Files...)
			}
			if _, stderr, err := gitRun(knowDir, addArgs...); err != nil {
				return CommitResult{OK: false, Stage: "git-add", Errors: []string{strings.TrimSpace(stderr)}}, err
			}
			msg := strings.TrimSpace(co.Message)
			if msg == "" {
				msg = "Dreaming nightly knowledge consolidation"
			}
			stdout, stderr, err := gitRun(knowDir, "commit", "-m", msg)
			if err != nil && !strings.Contains(stdout+stderr, "nothing to commit") {
				return CommitResult{OK: false, Stage: "git-commit", Errors: []string{strings.TrimSpace(stderr)}}, err
			}
		}
		if stdout, _, err := gitRun(knowDir, "rev-parse", "HEAD"); err == nil {
			committedSHA = strings.TrimSpace(stdout)
		}
	}

	state, err := LoadOrBootstrapState(p, opts)
	if err != nil {
		return CommitResult{OK: false, Stage: "state-load"}, err
	}
	if state.Sources == nil {
		state.Sources = map[string]SourceState{}
	}
	ts := nowISO()
	updated := 0

	if co.BatchJSON != "" {
		raw, err := os.ReadFile(co.BatchJSON)
		if err != nil {
			return CommitResult{OK: false, Stage: "batch-read"}, err
		}
		var batch CollectBatch
		if err := json.Unmarshal(raw, &batch); err != nil {
			return CommitResult{OK: false, Stage: "batch-parse"}, err
		}
		for tid, entry := range batch.BootstrapSeeded {
			origin := entry.Origin
			if origin == "" {
				origin = "bootstrap"
			}
			state.Sources[tid] = SourceState{
				SHA256:      entry.SHA256,
				ProcessedAt: ts,
				Origin:      origin,
			}
			updated++
		}
		for _, item := range batch.AutoSkip {
			state.Sources[item.ID] = SourceState{
				SHA256:      item.SHA256,
				ProcessedAt: ts,
				Outcome:     "auto_skip:" + item.Reason,
			}
			updated++
		}
		var filter map[string]bool
		if len(co.ProcessedIDs) > 0 {
			filter = map[string]bool{}
			for _, id := range co.ProcessedIDs {
				filter[id] = true
			}
		}
		for _, items := range batch.ByProject {
			for _, item := range items {
				if filter != nil && !filter[item.ID] {
					continue
				}
				state.Sources[item.ID] = SourceState{
					SHA256:      item.SHA256,
					ProcessedAt: ts,
					Outcome:     "consolidated",
				}
				updated++
			}
		}
	}

	state.UpdatedAt = ts
	state.KnowledgeCommit = committedSHA
	if err := writeJSONFile(statePath, state); err != nil {
		return CommitResult{OK: false, Stage: "state-write"}, err
	}

	return CommitResult{
		OK:              true,
		KnowledgeCommit: committedSHA,
		StatePath:       statePath,
		SourcesUpdated:  updated,
		TotalSources:    len(state.Sources),
	}, nil
}
