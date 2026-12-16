package codex

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/executor"
)

func writeFakeCLI(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI helper")
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDetectChecksBinaryVersionAndAuth(t *testing.T) {
	bin := writeFakeCLI(t, "fake-codex", `if [ "$1" = "--version" ]; then echo "codex 1.2.3"; exit 0; fi; exit 1`)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))

	e := Executor{}
	res := e.Detect(context.Background(), bin)
	if !res.Installed || res.BinaryPath != bin || res.Version != "codex 1.2.3" || res.AuthState != "missing" {
		t.Fatalf("unexpected probe without auth: %+v", res)
	}

	t.Setenv("OPENAI_API_KEY", "test-key")
	res = e.Detect(context.Background(), bin)
	if res.AuthState != "likely_ready" {
		t.Fatalf("expected likely_ready with OPENAI_API_KEY: %+v", res)
	}

	t.Setenv("OPENAI_API_KEY", "")
	codexHome := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	res = e.Detect(context.Background(), bin)
	if res.AuthState != "likely_ready" {
		t.Fatalf("expected likely_ready with auth.json: %+v", res)
	}
}

func TestValidateConfigAndBuildCommand(t *testing.T) {
	e := Executor{}
	for _, effort := range []string{"", "low", "medium", "high", "xhigh", "max", "ultra"} {
		if err := e.ValidateConfig(executor.Config{Effort: effort}); err != nil {
			t.Fatalf("valid effort %q rejected: %v", effort, err)
		}
	}
	if err := e.ValidateConfig(executor.Config{Effort: "invalid"}); err == nil {
		t.Fatal("invalid effort accepted")
	}
	if _, err := e.BuildCommand(context.Background(), executor.Config{}, executor.RunSpec{Effort: "invalid"}); err == nil {
		t.Fatal("invalid run effort accepted")
	}

	// Empty model must not emit -m.
	cmd, err := e.BuildCommand(context.Background(), executor.Config{}, executor.RunSpec{
		WorkspaceRoot: "/ws",
		RunDir:        "/ws/tasks/t1/.run",
		Prompt:        "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cmd.Args, "-m") {
		t.Fatalf("empty model passed -m: %v", cmd.Args)
	}
	if cmd.Stdin != "hello" || cmd.Args[len(cmd.Args)-1] != "-" {
		t.Fatalf("unexpected stdin/args: %+v", cmd)
	}
	if !slices.Contains(cmd.Args, `sandbox_mode="workspace-write"`) {
		t.Fatalf("missing default sandbox_mode: %v", cmd.Args)
	}

	// Explicit model, effort, unattended, resume, and extra options.
	cmd, err = e.BuildCommand(context.Background(), executor.Config{Model: "cfg-model", Effort: "high"}, executor.RunSpec{
		WorkspaceRoot: "/ws",
		RunDir:        "/ws/tasks/t1/.run",
		Prompt:        "continue",
		Model:         "spec-model",
		Effort:        "medium",
		SessionID:     "thread-42",
		Resume:        true,
		Unattended:    true,
		SandboxMode:   "danger-full-access",
		ExtraOptions:  []string{"--extra", "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"-m spec-model",
		`model_reasoning_effort="medium"`,
		`approval_policy="never"`,
		`sandbox_mode="danger-full-access"`,
		"--extra 1",
		"resume thread-42 -",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in args: %s", want, joined)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.BuildCommand(ctx, executor.Config{}, executor.RunSpec{}); err == nil {
		t.Fatal("canceled context accepted")
	}
}

func TestParseStreamLineAndResumeHint(t *testing.T) {
	e := Executor{}
	var state executor.TurnState
	lines := []string{
		`{"type":"thread.started","thread_id":"th-1"}`,
		`{"type":"turn.started"}`,
		`{"type":"item.started","item":{"type":"command_execution"}}`,
		`{"type":"item.completed","item":{"type":"file_change"}}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"All done"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":5}}`,
	}
	for _, line := range lines {
		if err := e.ParseStreamLine([]byte(line), &state); err != nil {
			t.Fatalf("parse %s: %v", line, err)
		}
	}
	if state.SessionID != "th-1" || state.ExecutionStartedAt == "" || state.ExecutionStartEvent != "turn.started" {
		t.Fatalf("unexpected execution state: %+v", state)
	}
	if !state.Completed || state.FinalMessage != "All done" || !strings.Contains(string(state.Usage), `"input_tokens":10`) {
		t.Fatalf("unexpected completion state: %+v", state)
	}
	if !slices.Equal(state.ProgressLines, []string{"command_execution started", "file_change completed"}) {
		t.Fatalf("unexpected progress lines: %v", state.ProgressLines)
	}

	var failed executor.TurnState
	if err := e.ParseStreamLine([]byte(`{"type":"turn.failed","error":{"message":"boom"}}`), &failed); err != nil {
		t.Fatal(err)
	}
	if failed.FailedReason != "boom" {
		t.Fatalf("failed reason = %q", failed.FailedReason)
	}
	if err := e.ParseStreamLine([]byte(`not-json`), &failed); err == nil {
		t.Fatal("invalid JSON accepted")
	}

	hint := e.ResumeHint("", "/tmp/my project", "th-1")
	if hint != "cd '/tmp/my project' && 'codex' resume 'th-1'" {
		t.Fatalf("unexpected resume hint: %s", hint)
	}
}

func TestParseStreamLineRecordsFileChanges(t *testing.T) {
	e := Executor{}
	var state executor.TurnState
	line := `{"type":"item.completed","item":{"type":"file_change","changes":[{"path":"projects/a/artifacts/spec.md","kind":"add"},{"path":"projects/a/artifacts/old.md","kind":"delete"},{"path":"projects/a/artifacts/plan.md","kind":"update"}]}}`
	if err := e.ParseStreamLine([]byte(line), &state); err != nil {
		t.Fatal(err)
	}
	want := []string{"projects/a/artifacts/spec.md", "projects/a/artifacts/plan.md"}
	if !slices.Equal(state.WrittenPaths, want) {
		t.Fatalf("written paths = %v, want %v", state.WrittenPaths, want)
	}
}
