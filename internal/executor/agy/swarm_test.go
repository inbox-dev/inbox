package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/inbox-dev/inbox/internal/executor"
)

func TestParseStreamAndProgressExpandedCommandsAndSwarmTools(t *testing.T) {
	e := Executor{}
	var turn executor.TurnState
	initLine := []byte(`{"event":"init","conversation_id":"conv-1","init":{"expanded_commands":[{"name":"swarm","type":"system"},{"name":"goal","type":"system"}]}}`)
	if err := e.ParseStreamLine(initLine, &turn); err != nil {
		t.Fatalf("ParseStreamLine init: %v", err)
	}
	wantCmds := []string{"/swarm", "/goal"}
	if !reflect.DeepEqual(turn.ExpandedCommands, wantCmds) {
		t.Fatalf("ExpandedCommands = %v, want %v", turn.ExpandedCommands, wantCmds)
	}

	ps := executor.NewProgressState(nil)
	var rawInit map[string]json.RawMessage
	_ = json.Unmarshal(initLine, &rawInit)
	evs := e.ParseProgressLine(rawInit, turn, ps)
	if len(evs) != 1 || evs[0].Entry != "slash: /swarm, /goal" {
		t.Fatalf("unexpected init progress events: %+v", evs)
	}

	toolLine := []byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"swarm","tool_info":{"name":"swarm","parameters":{"action":"add","name":"auditor"}}}}`)
	var rawTool map[string]json.RawMessage
	_ = json.Unmarshal(toolLine, &rawTool)
	evs = e.ParseProgressLine(rawTool, turn, ps)
	if len(evs) != 1 || evs[0].Entry == "" || !containsAll(evs[0].Entry, "swarm", "add auditor") {
		t.Fatalf("unexpected swarm tool progress event: %+v", evs)
	}
}

func TestBuildCompactCommand(t *testing.T) {
	e := Executor{}
	if _, ok := e.BuildCompactCommand(""); ok {
		t.Fatal("expected empty session to return ok=false")
	}
	args, ok := e.BuildCompactCommand("conv-123")
	if !ok {
		t.Fatal("expected ok=true")
	}
	want := []string{"conversations", "compact", "--yes", "conv-123"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %v, want %v", args, want)
	}
}

func TestReadSwarmState(t *testing.T) {
	agyHome := t.TempDir()
	t.Setenv("AGY_HOME", agyHome)
	convID := "conv-swarm-1"
	swarmDir := filepath.Join(agyHome, "brain", convID, ".system_generated", "swarm")
	logsDir := filepath.Join(agyHome, "brain", convID, ".system_generated", "logs")
	if err := os.MkdirAll(swarmDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(logsDir, 0755); err != nil {
		t.Fatal(err)
	}
	plan := `{"goal":{"title":"Refactor router","line":"Split slash routing cleanly"},"tasks":{"parser":"Add parser","tests":"Add unit tests"}}`
	if err := os.WriteFile(filepath.Join(swarmDir, "plan.json"), []byte(plan), 0644); err != nil {
		t.Fatal(err)
	}
	roster := `{"members":[{"name":"parser","state":"working"},{"name":"tests","state":"waiting"}]}`
	if err := os.WriteFile(filepath.Join(swarmDir, "roster.json"), []byte(roster), 0644); err != nil {
		t.Fatal(err)
	}
	transcriptPath := filepath.Join(logsDir, "transcript.jsonl")
	if err := os.WriteFile(transcriptPath, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	snap := (Executor{}).ReadSwarmState(convID)
	if snap == nil {
		t.Fatal("expected non-nil SwarmSnapshot")
	}
	if snap.Title != "Refactor router" || snap.Goal != "Split slash routing cleanly" {
		t.Fatalf("unexpected header: %+v", snap)
	}
	if snap.TranscriptPath != transcriptPath {
		t.Fatalf("TranscriptPath = %q, want %q", snap.TranscriptPath, transcriptPath)
	}
	if len(snap.Workers) != 2 || snap.Workers[0].Name != "parser" || snap.Workers[0].Status != "working" || snap.Workers[1].Name != "tests" || snap.Workers[1].Status != "waiting" {
		t.Fatalf("unexpected workers: %+v", snap.Workers)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !containsStr(s, sub) {
			return false
		}
	}
	return true
}

func containsStr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
