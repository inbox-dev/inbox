package agy

import (
	"context"
	"errors"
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

func TestDetectChecksVersionAndAuth(t *testing.T) {
	bin := writeFakeCLI(t, "fake-agy", `if [ "$1" = "--version" ]; then echo "agy 2.0.0"; exit 0; fi; exit 1`)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("AGY_HOME", filepath.Join(home, ".agy"))

	e := Executor{}
	res := e.Detect(context.Background(), bin)
	if !res.Installed || res.Version != "agy 2.0.0" || res.AuthState != "unknown" {
		t.Fatalf("unexpected probe without auth: %+v", res)
	}

	t.Setenv("GEMINI_API_KEY", "test-key")
	res = e.Detect(context.Background(), bin)
	if res.AuthState != "likely_ready" {
		t.Fatalf("expected likely_ready with GEMINI_API_KEY: %+v", res)
	}
}

func TestBuildCommandAllowsEmptyModelAndResume(t *testing.T) {
	e := Executor{}
	for _, effort := range []string{"", "low", "medium", "high", "xhigh", "max"} {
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
	cmd, err := e.BuildCommand(context.Background(), executor.Config{}, executor.RunSpec{
		WorkspaceRoot: "/ws",
		Prompt:        "inspect repo",
	})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cmd.Args, "--model") || slices.Contains(cmd.Args, "--effort") || slices.Contains(cmd.Args, "--conversation") {
		t.Fatalf("unexpected optional flags for empty spec: %v", cmd.Args)
	}

	cmd, err = e.BuildCommand(context.Background(), executor.Config{Model: "gemini-2.5-pro", Effort: "high"}, executor.RunSpec{
		WorkspaceRoot: "/ws",
		Prompt:        "continue",
		SessionID:     "conv-7",
		Resume:        true,
		Unattended:    true,
		ExtraOptions:  []string{"--log-file", "/tmp/agy.log"},
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"-p continue",
		"--output-format stream-json",
		"--add-dir /ws",
		"--model gemini-2.5-pro",
		"--effort high",
		"--dangerously-skip-permissions",
		"--conversation conv-7",
		"--log-file /tmp/agy.log",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in args: %s", want, joined)
		}
	}
}

func TestParseStreamLineQuotaTransientAndResumeHint(t *testing.T) {
	e := Executor{}
	state := executor.TurnState{Language: "zh"}
	lines := []string{
		`{"event":"init","conversation_id":"conv-1","init":{}}`,
		`{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"tool"}}`,
		`{"event":"step_update","step_update":{"state":"DONE","step_type":"agent_response"}}`,
		`{"event":"result","conversation_id":"conv-1","result":{"status":"SUCCESS","response":"Completed","stats":{"total_tokens":42},"denied_actions":[{"display_name":"shell"}]}}`,
	}
	for _, line := range lines {
		if err := e.ParseStreamLine([]byte(line), &state); err != nil {
			t.Fatalf("parse %s: %v", line, err)
		}
	}
	if state.SessionID != "conv-1" || !state.SessionConfirmed || state.ExecutionStartedAt == "" || state.ExecutionStartEvent != "step_update" {
		t.Fatalf("unexpected execution state: %+v", state)
	}
	if !state.Completed || !state.AgyTurnComplete || state.AgyRawStatus != "SUCCESS" || state.FinalMessage != "Completed" {
		t.Fatalf("unexpected result state: %+v", state)
	}
	if !strings.Contains(string(state.Usage), `"total_tokens":42`) || !slices.Equal(state.AgyDenied, []string{"shell"}) {
		t.Fatalf("unexpected usage/denied: %+v", state)
	}
	if len(state.ProgressLines) != 2 || state.ProgressLines[0] != "会话状态更新" {
		t.Fatalf("unexpected localized progress: %v", state.ProgressLines)
	}

	var failed executor.TurnState
	if err := e.ParseStreamLine([]byte(`{"event":"result","result":{"status":"ERROR","error":"rate limited"}}`), &failed); err != nil {
		t.Fatal(err)
	}
	if failed.Completed || failed.FailedReason != "rate limited" {
		t.Fatalf("unexpected error state: %+v", failed)
	}

	if !e.IsTransient(errors.New("EOF")) || !e.IsTransient(errors.New("503 service unavailable")) || e.IsTransient(errors.New("401 unauthorized")) {
		t.Fatal("IsTransient classification wrong")
	}
	for _, transient := range []string{
		"Service Unavailable",
		"authentication failed or timed out",
		"dial tcp: lookup example.com: no such host",
		"connect: network is unreachable",
		`invalid model selection (--model "gemini-4-neon" --effort "xhigh"): --effort is not supported for model "gemini-4-neon"`,
	} {
		if !IsTransientStartupError(transient) {
			t.Fatalf("expected transient startup error for %q", transient)
		}
		if !e.IsTransient(errors.New(transient)) {
			t.Fatalf("expected IsTransient=true for %q", transient)
		}
	}
	for _, nonTransient := range []string{"401 UNAUTHENTICATED", "please sign in"} {
		if IsTransientStartupError(nonTransient) {
			t.Fatalf("expected non-transient startup error for %q", nonTransient)
		}
	}

	if !slices.Equal(UsageCommand(), []string{"usage", "--json"}) {
		t.Fatalf("unexpected UsageCommand: %v", UsageCommand())
	}
	quota, err := ParseQuota([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`))
	if err != nil || string(quota) != `{"groups":[]}` {
		t.Fatalf("ParseQuota failed: %s %v", quota, err)
	}
	if _, err := ParseQuota([]byte(`{"status":"ERROR"}`)); err == nil {
		t.Fatal("invalid quota accepted")
	}

	orchestratorQuota := []byte(`{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.54,"reset_time":"2026-12-03T05:39:36Z"}]},{"name":"Claude and GPT models","buckets":[{"window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}`)
	if left := QuotaLeft(orchestratorQuota, "orchestrator-neon"); left["5h"] != 54 {
		t.Fatalf("expected orchestrator model to match Gemini group, got %+v", left)
	}
	if got := FormatQuota(orchestratorQuota, "claude-sonnet-5-5", "zh"); got != "7d 剩 100%" {
		t.Fatalf("expected epoch zero reset_time to be omitted, got %q", got)
	}

	if hint := e.ResumeHint("", "/work/dir", "conv-1"); hint != "cd '/work/dir' && 'agy' --conversation 'conv-1'" {
		t.Fatalf("unexpected resume hint: %s", hint)
	}
}

func TestParseStreamLineCapturesAgentResponseStepAndPreservesOnEmptyResult(t *testing.T) {
	e := Executor{}
	var state executor.TurnState
	lines := []string{
		`{"event":"init","conversation_id":"conv-2","init":{}}`,
		`{"event":"step_update","step_update":{"step_index":5,"state":"ACTIVE","step_type":"agent_response","text_delta":"Concise "}}`,
		`{"event":"step_update","step_update":{"step_index":5,"state":"DONE","step_type":"agent_response","text_delta":"answer."}}`,
		`{"event":"result","conversation_id":"conv-2","result":{"status":"ERROR","response":"","error":"stale"}}`,
	}
	for _, line := range lines {
		if err := e.ParseStreamLine([]byte(line), &state); err != nil {
			t.Fatalf("parse %s: %v", line, err)
		}
	}
	if !state.AgyTurnComplete || state.FinalMessage != "Concise answer." {
		t.Fatalf("expected streamed agent_response preserved in FinalMessage, got %+v", state)
	}
}

func TestParseStreamLineKeepsLastAgentResponseOverConcatenatedResult(t *testing.T) {
	e := Executor{}
	var state executor.TurnState
	lines := []string{
		`{"event":"init","conversation_id":"conv-3","init":{}}`,
		`{"event":"step_update","step_update":{"step_index":62,"state":"DONE","step_type":"agent_response","text_delta":"Running pre-push gate...\n"}}`,
		`{"event":"step_update","step_update":{"step_index":64,"state":"DONE","step_type":"agent_response"}}`,
		`{"event":"step_update","step_update":{"step_index":70,"state":"DONE","step_type":"agent_response","text_delta":"Pushing develop...\n"}}`,
		`{"event":"step_update","step_update":{"step_index":76,"state":"ACTIVE","step_type":"agent_response","text_delta":"All synced, "}}`,
		`{"event":"step_update","step_update":{"step_index":76,"state":"DONE","step_type":"agent_response","text_delta":"MR !1023 created.\n"}}`,
		`{"event":"result","conversation_id":"conv-3","result":{"status":"SUCCESS","response":"Running pre-push gate...\nPushing develop...\nAll synced, MR !1023 created.\n"}}`,
	}
	for _, line := range lines {
		if err := e.ParseStreamLine([]byte(line), &state); err != nil {
			t.Fatalf("parse %s: %v", line, err)
		}
	}
	want := "All synced, MR !1023 created.\n"
	if !state.Completed || state.FinalMessage != want {
		t.Fatalf("expected last agent_response %q, got %q", want, state.FinalMessage)
	}
}

func TestBuildClassificationCommandTimeoutAndUnwrap(t *testing.T) {
	e := Executor{}
	cmd, err := e.BuildClassificationCommand(executor.Config{Model: "gemini-fast"}, "classify", "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, " ")
	for _, want := range []string{"--effort low", "--print-timeout 40s", "--model gemini-fast"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("classification args missing %q: %s", want, joined)
		}
	}
	unwrapped := cmd.UnwrapOutput([]byte(`{"response":"{\"status\":\"review\"}"}`))
	if string(unwrapped) != `{"status":"review"}` {
		t.Fatalf("unexpected unwrapped output: %s", unwrapped)
	}
}

func TestParseStreamLineRecordsWrittenPathsOnly(t *testing.T) {
	e := Executor{}
	var state executor.TurnState
	lines := []string{
		`{"event":"step_update","step_update":{"step_index":1,"step_type":"tool","state":"DONE","tool_info":{"name":"read_file","parameters":{"Path":"/ws/projects/a/artifacts/ref.png"}}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"step_type":"tool","state":"ACTIVE","tool_info":{"name":"write_file","parameters":{"Path":"/ws/projects/a/artifacts/prd.md"}}}}`,
		`{"event":"step_update","step_update":{"step_index":3,"step_type":"tool","state":"DONE","tool_info":{"name":"edit_file","parameters":{"Path":"/ws/projects/a/artifacts/design.md"}}}}`,
	}
	for _, line := range lines {
		if err := e.ParseStreamLine([]byte(line), &state); err != nil {
			t.Fatal(err)
		}
	}
	if len(state.WrittenPaths) != 2 || state.WrittenPaths[0] != "/ws/projects/a/artifacts/prd.md" || state.WrittenPaths[1] != "/ws/projects/a/artifacts/design.md" {
		t.Fatalf("unexpected written paths: %#v", state.WrittenPaths)
	}
}

func TestFormatStartupErrorCompactLocalizedLabels(t *testing.T) {
	cases := []struct {
		raw    string
		wantZH string
		wantEN string
	}{
		{
			raw:    `error: Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist": Service Unavailable`,
			wantZH: "服务暂不可用 (503)",
			wantEN: "service unavailable (503)",
		},
		{
			raw:    `error: Eligibility check failed: https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist: Service Unavailabl…`,
			wantZH: "服务暂不可用 (503)",
			wantEN: "service unavailable (503)",
		},
		{
			raw:    `Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchUserInfo": EOF`,
			wantZH: "连接中断 (EOF)",
			wantEN: "connection closed (EOF)",
		},
		{
			raw:    `Post "https://example.invalid/v1": TLS handshake timeout`,
			wantZH: "连接超时",
			wantEN: "connection timed out",
		},
		{
			raw:    `invalid model selection (--model "x" --effort "xhigh"): --effort is not supported for model "x"`,
			wantZH: "模型配置加载波动",
			wantEN: "model catalog hiccup",
		},
		{
			raw:    `dial tcp: lookup example.com: no such host`,
			wantZH: "网络连接失败",
			wantEN: "network connection error",
		},
		{
			raw:    "",
			wantZH: "网络连接失败",
			wantEN: "network connection error",
		},
	}
	for _, tc := range cases {
		if got := FormatStartupError(tc.raw, "zh"); got != tc.wantZH {
			t.Errorf("FormatStartupError(%q, zh) = %q, want %q", tc.raw, got, tc.wantZH)
		}
		if got := FormatStartupError(tc.raw, "en"); got != tc.wantEN {
			t.Errorf("FormatStartupError(%q, en) = %q, want %q", tc.raw, got, tc.wantEN)
		}
	}
	fallback := FormatStartupError(`error: https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist unexpected glitch`, "en")
	if strings.Contains(fallback, "https://") || !strings.Contains(fallback, "unexpected glitch") {
		t.Fatalf("expected URL stripped from fallback label, got %q", fallback)
	}
}
