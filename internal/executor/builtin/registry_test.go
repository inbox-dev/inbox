package builtin

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/inbox-dev/inbox/internal/executor"
)

func TestNewRegistryContainsAllFourBuiltins(t *testing.T) {
	r := NewRegistry()
	want := []string{"agy", "codex", "grok", "pi"}
	if got := r.IDs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("IDs() = %v, want %v", got, want)
	}
	for _, id := range want {
		e, ok := r.Get(id)
		if !ok || e.ID() != id || e.DisplayName() == "" {
			t.Fatalf("invalid builtin %q: %v %v", id, e, ok)
		}
	}
}

func TestBuiltinExecutorsPreserveSpecEnvAndResumeHint(t *testing.T) {
	r := NewRegistry()
	env := []string{"INBOX_TASK_ID=demo-task", "INBOX_PARENT_TASK_ID=parent-1"}
	spec := executor.RunSpec{
		WorkspaceRoot: "/tmp/ws",
		TaskDir:       "/tmp/ws/.inbox/tasks/demo-task",
		RunDir:        "/tmp/ws/.inbox/tasks/demo-task/.run",
		ProjectDir:    "/tmp/repo",
		Prompt:        "hello",
		ContractPath:  "/tmp/ws/settings/contract.md",
		Env:           env,
	}
	for _, id := range r.IDs() {
		e, _ := r.Get(id)
		cmd, err := e.BuildCommand(context.Background(), executor.Config{Command: id}, spec)
		if err != nil {
			t.Fatalf("%s BuildCommand: %v", id, err)
		}
		for _, wantEnv := range env {
			if !slices.Contains(cmd.Env, wantEnv) {
				t.Fatalf("%s dropped spec.Env entry %q: got %v", id, wantEnv, cmd.Env)
			}
		}
		if hint := e.ResumeHint(id, "/tmp/repo", "sess-123"); hint == "" {
			t.Fatalf("%s returned empty ResumeHint", id)
		}
	}
}
