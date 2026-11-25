package grok

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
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

func TestDetectChecksVersionAndAuth(t *testing.T) {
	bin := writeFakeCLI(t, "fake-grok", `if [ "$1" = "--version" ]; then echo "grok 0.9.0"; exit 0; fi; exit 1`)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XAI_API_KEY", "")
	t.Setenv("GROK_HOME", filepath.Join(home, ".grok"))

	e := Executor{}
	res := e.Detect(context.Background(), bin)
	if !res.Installed || res.BinaryPath != bin || res.Version != "grok 0.9.0" || res.AuthState != "missing" {
		t.Fatalf("unexpected probe without auth: %+v", res)
	}
	if res.LoginCommand != "grok login" || res.InstallHint == "" {
		t.Fatalf("missing hints: %+v", res)
	}

	t.Setenv("XAI_API_KEY", "xai-test")
	res = e.Detect(context.Background(), bin)
	if res.AuthState != "likely_ready" {
		t.Fatalf("expected likely_ready with XAI_API_KEY: %+v", res)
	}

	t.Setenv("XAI_API_KEY", "")
	grokHome := filepath.Join(home, ".grok")
	if err := os.MkdirAll(grokHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(grokHome, "auth.json"), []byte(`{"token":"ok"}`), 0600); err != nil {
		t.Fatal(err)
	}
	res = e.Detect(context.Background(), bin)
	if res.AuthState != "likely_ready" {
		t.Fatalf("expected likely_ready with GROK_HOME/auth.json: %+v", res)
	}
}

func TestBuildCommandFlagsSandboxAndEmptyModel(t *testing.T) {
	e := Executor{}
	uuidRE := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

	// Empty model must not emit --model; empty SessionID generates a UUIDv4.
	cmd, err := e.BuildCommand(context.Background(), executor.Config{}, executor.RunSpec{
		Prompt: "fix bug",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !uuidRE.MatchString(cmd.SessionID) {
		t.Fatalf("generated session id is not UUIDv4: %q", cmd.SessionID)
	}
	if slices.Contains(cmd.Args, "--model") || slices.Contains(cmd.Args, "--always-approve") {
		t.Fatalf("unexpected optional flags: %v", cmd.Args)
	}
	wantPrefix := []string{"--no-auto-update", "-p", "fix bug", "--output-format", "streaming-json", "--session-id", cmd.SessionID}
	if !slices.Equal(cmd.Args, wantPrefix) {
		t.Fatalf("args = %v, want %v", cmd.Args, wantPrefix)
	}

	// Unattended defaults sandbox to workspace, supports optional model and profiles.
	cmd, err = e.BuildCommand(context.Background(), executor.Config{Model: "grok-code-fast-1"}, executor.RunSpec{
		Prompt:       "run tests",
		SessionID:    "sess-9",
		Unattended:   true,
		ExtraOptions: []string{"--verbose"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--no-auto-update", "-p", "run tests", "--output-format", "streaming-json",
		"--session-id", "sess-9", "--model", "grok-code-fast-1",
		"--always-approve", "--sandbox", "workspace", "--verbose",
	}
	if !slices.Equal(cmd.Args, want) || cmd.SessionID != "sess-9" {
		t.Fatalf("args = %v (sid=%q), want %v", cmd.Args, cmd.SessionID, want)
	}

	for _, profile := range []string{"workspace", "devbox", "strict", "read-only"} {
		if _, err := e.BuildCommand(context.Background(), executor.Config{}, executor.RunSpec{
			Prompt:      "ok",
			Unattended:  true,
			SandboxMode: profile,
		}); err != nil {
			t.Fatalf("valid sandbox %q rejected: %v", profile, err)
		}
	}
	if _, err := e.BuildCommand(context.Background(), executor.Config{}, executor.RunSpec{
		Prompt:      "bad",
		Unattended:  true,
		SandboxMode: "unrestricted",
	}); err == nil {
		t.Fatal("invalid sandbox accepted")
	}
}

func TestParseStreamLineAllEventsAndFakeCLIExecution(t *testing.T) {
	bin := writeFakeCLI(t, "fake-grok", `
cat <<'EOF'
{"type":"init","session_id":"sess-cli-1"}
{"type":"system","data":{"session_id":"sess-cli-1"}}
{"type":"step_start","data":{"step":1}}
{"type":"tool_use","data":{"name":"bash"}}
{"type":"tool_result","data":{"ok":true}}
{"type":"text","data":{"text":"Hello "}}
{"type":"text","text":"world"}
{"type":"step_finish","data":{"reason":"stop","usage":{"input_tokens":12,"output_tokens":8}}}
EOF
`)
	e := Executor{}
	spec := executor.RunSpec{
		Prompt:     "say hello",
		SessionID:  "sess-cli-1",
		Unattended: true,
	}
	cmdSpec, err := e.BuildCommand(context.Background(), executor.Config{}, spec)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(context.Background(), bin, cmdSpec.Args...).Output()
	if err != nil {
		t.Fatalf("fake grok failed: %v", err)
	}

	var state executor.TurnState
	scan := bufio.NewScanner(bytes.NewReader(out))
	for scan.Scan() {
		if err := e.ParseStreamLine(scan.Bytes(), &state); err != nil {
			t.Fatalf("parse line %q: %v", scan.Text(), err)
		}
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	if state.SessionID != "sess-cli-1" || state.ExecutionStartedAt == "" || state.ExecutionStartEvent != "step_start" {
		t.Fatalf("unexpected execution state: %+v", state)
	}
	if !state.Completed || state.FinalMessage != "Hello world" || !strings.Contains(string(state.Usage), `"output_tokens":8`) {
		t.Fatalf("unexpected completion state: %+v", state)
	}
	wantProgress := []string{"Step started", "Tool started", "Tool finished", "Step finished"}
	if !slices.Equal(state.ProgressLines, wantProgress) {
		t.Fatalf("progress = %v, want %v", state.ProgressLines, wantProgress)
	}

	// Explicit error event (nested under data and top-level).
	var errState executor.TurnState
	if err := e.ParseStreamLine([]byte(`{"type":"error","data":{"message":"quota exceeded"}}`), &errState); err != nil {
		t.Fatal(err)
	}
	if errState.FailedReason != "quota exceeded" {
		t.Fatalf("FailedReason = %q, want quota exceeded", errState.FailedReason)
	}

	// Explicit result event completes turn.
	var resState executor.TurnState
	if err := e.ParseStreamLine([]byte(`{"type":"result","data":{"text":"final","usage":{"total_tokens":20}}}`), &resState); err != nil {
		t.Fatal(err)
	}
	if !resState.Completed || resState.FinalMessage != "final" || !strings.Contains(string(resState.Usage), `"total_tokens":20`) {
		t.Fatalf("unexpected result state: %+v", resState)
	}

	if hint := e.ResumeHint("", "/tmp/proj", "sess-cli-1"); hint != "cd '/tmp/proj' && 'grok' --session-id 'sess-cli-1'" {
		t.Fatalf("unexpected resume hint: %s", hint)
	}
}
