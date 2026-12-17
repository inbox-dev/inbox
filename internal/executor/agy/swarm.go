package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
)

func (Executor) BuildCompactCommand(sessionID string) ([]string, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, false
	}
	return []string{"conversations", "compact", "--yes", sessionID}, true
}

func parseAgyExpandedCommands(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var items []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		name := strings.TrimPrefix(strings.TrimSpace(item.Name), "/")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, "/"+name)
	}
	return out
}

func formatAgySwarmParams(action, name, title string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "title":
		if title != "" {
			return "title: " + title
		}
		return "title"
	case "add", "kill", "model":
		if name != "" {
			return action + " " + name
		}
		return action
	default:
		if action != "" && name != "" {
			return action + " " + name
		}
		return firstNonEmpty(action, name, title)
	}
}

func agyHomeDir() string {
	if env := strings.TrimSpace(os.Getenv("AGY_HOME")); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// ReadSwarmState reads agy's native swarm overview files from
// <AGY_HOME>/brain/<sessionID>/.system_generated/swarm/ when present.
func (Executor) ReadSwarmState(sessionID string) *executor.SwarmSnapshot {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.ContainsAny(sessionID, `/\`) {
		return nil
	}
	base := agyHomeDir()
	if base == "" {
		return nil
	}
	brainDir := filepath.Join(base, "brain", sessionID)
	swarmDir := filepath.Join(brainDir, ".system_generated", "swarm")
	planPath := filepath.Join(swarmDir, "plan.json")
	raw, err := os.ReadFile(planPath)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var plan struct {
		Goal struct {
			Title string `json:"title"`
			Line  string `json:"line"`
		} `json:"goal"`
		Tasks map[string]string `json:"tasks"`
	}
	if json.Unmarshal(raw, &plan) != nil {
		return nil
	}
	statuses := readSwarmRosterStatuses(swarmDir)
	names := make([]string, 0, len(plan.Tasks))
	for name := range plan.Tasks {
		names = append(names, name)
	}
	sort.Strings(names)
	workers := make([]executor.SwarmWorker, 0, len(names))
	for _, name := range names {
		workers = append(workers, executor.SwarmWorker{
			Name:   name,
			Task:   strings.TrimSpace(plan.Tasks[name]),
			Status: statuses[name],
		})
	}
	snap := &executor.SwarmSnapshot{
		Title:    strings.TrimSpace(plan.Goal.Title),
		Goal:     strings.TrimSpace(plan.Goal.Line),
		Workers:  workers,
		PlanPath: planPath,
	}
	transcript := filepath.Join(brainDir, ".system_generated", "logs", "transcript.jsonl")
	if info, statErr := os.Stat(transcript); statErr == nil && info.Mode().IsRegular() {
		snap.TranscriptPath = transcript
	}
	if snap.Title == "" && snap.Goal == "" && len(snap.Workers) == 0 {
		return nil
	}
	return snap
}

func readSwarmRosterStatuses(swarmDir string) map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(filepath.Join(swarmDir, "roster.json"))
	if err != nil || len(raw) == 0 {
		return out
	}
	var list []struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	if json.Unmarshal(raw, &list) == nil {
		for _, item := range list {
			if item.Name != "" && item.State != "" {
				out[item.Name] = item.State
			}
		}
		return out
	}
	var wrapped struct {
		Members []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"members"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		for _, item := range wrapped.Members {
			if item.Name != "" && item.State != "" {
				out[item.Name] = item.State
			}
		}
	}
	return out
}
