package pi

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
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

func TestDetectAndBuildCommand(t *testing.T) {
	bin := writeFakeCLI(t, "fake-pi", `if [ "$1" = "--version" ]; then echo "pi 0.4.1"; exit 0; fi; exit 1`)
	e := Executor{}
	res := e.Detect(context.Background(), bin)
	if !res.Installed || res.BinaryPath != bin || res.Version != "pi 0.4.1" {
		t.Fatalf("unexpected probe: %+v", res)
	}

	uuidRE := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	cmd, err := e.BuildCommand(context.Background(), executor.Config{}, executor.RunSpec{
		ContractPath: "/ws/settings/contract.md",
		Prompt:       "summarize",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !uuidRE.MatchString(cmd.SessionID) {
		t.Fatalf("generated session id is not UUIDv4: %q", cmd.SessionID)
	}
	if slices.Contains(cmd.Args, "--model") {
		t.Fatalf("empty model passed --model: %v", cmd.Args)
	}
	if cmd.Args[len(cmd.Args)-1] != "summarize" {
		t.Fatalf("prompt not final arg: %v", cmd.Args)
	}

	cmd, err = e.BuildCommand(context.Background(), executor.Config{Model: "cfg-model"}, executor.RunSpec{
		ContractPath: "/ws/settings/contract.md",
		SessionID:    "pi-sess-1",
		Prompt:       "continue",
		ExtraOptions: []string{"--flag"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--print", "--mode", "json", "--session-id", "pi-sess-1",
		"-a", "--append-system-prompt", "Follow the contract in /ws/settings/contract.md",
		"--model", "cfg-model", "--flag", "continue",
	}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("args = %v, want %v", cmd.Args, want)
	}

	for _, effort := range []string{"", "off", "minimal", "low", "medium", "high", "xhigh", "max"} {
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
	cmd, err = e.BuildCommand(context.Background(), executor.Config{Model: "cfg-model", Effort: "low"}, executor.RunSpec{
		ContractPath: "/ws/settings/contract.md",
		SessionID:    "pi-sess-2",
		Effort:       "high",
		Prompt:       "think hard",
	})
	if err != nil {
		t.Fatal(err)
	}
	wantWithEffort := []string{
		"--print", "--mode", "json", "--session-id", "pi-sess-2",
		"-a", "--append-system-prompt", "Follow the contract in /ws/settings/contract.md",
		"--model", "cfg-model", "--thinking", "high", "think hard",
	}
	if !slices.Equal(cmd.Args, wantWithEffort) {
		t.Fatalf("args = %v, want %v", cmd.Args, wantWithEffort)
	}
}

func TestParseStreamLineAndResumeHint(t *testing.T) {
	e := Executor{}
	var state executor.TurnState
	lines := []string{
		`{"type":"session","id":"pi-1"}`,
		`{"type":"tool_execution_start"}`,
		`{"type":"message_end","message":{"role":"assistant","usage":{"input_tokens":7,"output_tokens":3},"content":[{"type":"text","text":"Line 1"},{"type":"tool_call","text":"ignored"},{"type":"text","text":"Line 2"}]}}`,
		`{"type":"agent_settled"}`,
	}
	for _, line := range lines {
		if err := e.ParseStreamLine([]byte(line), &state); err != nil {
			t.Fatalf("parse %s: %v", line, err)
		}
	}
	if state.SessionID != "pi-1" || state.ExecutionStartedAt == "" || state.ExecutionStartEvent != "tool_execution_start" {
		t.Fatalf("unexpected execution state: %+v", state)
	}
	if !state.Completed || state.FinalMessage != "Line 1\nLine 2" || !strings.Contains(string(state.Usage), `"input_tokens":7`) {
		t.Fatalf("unexpected completion state: %+v", state)
	}

	var failed executor.TurnState
	if err := e.ParseStreamLine([]byte(`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"provider failed"}}`), &failed); err != nil {
		t.Fatal(err)
	}
	if failed.FailedReason != "provider failed" {
		t.Fatalf("FailedReason = %q", failed.FailedReason)
	}

	if hint := e.ResumeHint("", "/tmp/repo", "pi-1"); hint != "cd '/tmp/repo' && 'pi' --session-id 'pi-1'" {
		t.Fatalf("unexpected resume hint: %s", hint)
	}
}
