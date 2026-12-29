package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestCleanRequestForPromptStripsAllFrontmatter(t *testing.T) {
	req := "---\neffort: \"high\"\nengine: \"agy\"\nmodel: \"gemini-4-neon\"\nproject: \"auto\"\ngoal: \"q4-launch\"\n---\n帮我看下测试环境的成本变化\n"
	got := cleanRequestForPrompt([]byte(req))
	want := "帮我看下测试环境的成本变化"
	if got != want {
		t.Fatalf("cleanRequestForPrompt = %q, want %q", got, want)
	}
}

func TestCleanRequestForPromptPreservesPlainTextAndMalformedFrontmatter(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain text",
			in:   "just do it\n",
			want: "just do it",
		},
		{
			name: "markdown horizontal rules",
			in:   "---\nfirst paragraph without colon\n---\nsecond paragraph\n",
			want: "---\nfirst paragraph without colon\n---\nsecond paragraph",
		},
		{
			name: "unclosed separator",
			in:   "---\nproject: auto\nno closing fence\n",
			want: "---\nproject: auto\nno closing fence",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanRequestForPrompt([]byte(tc.in)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildPromptNativeProtocolIsWYSIWYGAndFallbackCarriesGoal(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("demo-task")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Project: "demo", Goal: "ship-v2"}); err != nil {
		t.Fatal(err)
	}
	s := instance(p)
	cfg := settings.Defaults()
	raw := []byte("---\neffort: \"high\"\nengine: \"agy\"\nmodel: \"gemini-4-neon\"\nproject: \"auto\"\ngoal: \"ship-v2\"\n---\n第一行\n\n第二行\n")

	native := s.buildPrompt(taskDir, raw, "", false, true, cfg)
	if native != "第一行\n\n第二行\n" {
		t.Fatalf("native prompt leaked frontmatter or altered text: %q", native)
	}

	fallback := s.buildPrompt(taskDir, raw, "", false, false, cfg)
	if !strings.Contains(fallback, "GOAL=ship-v2\n") {
		t.Fatalf("fallback prompt missing GOAL binding: %q", fallback)
	}
	if strings.Contains(fallback, "effort:") || strings.Contains(fallback, "engine:") || strings.Contains(fallback, "model:") {
		t.Fatalf("fallback prompt leaked runner frontmatter: %q", fallback)
	}
	if !strings.HasSuffix(fallback, "\n\n第一行\n\n第二行\n") {
		t.Fatalf("fallback prompt did not preserve exact user body: %q", fallback)
	}
}

func TestHandleHookSessionStartIncludesGoalWhenSet(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "AGENTS.md"), []byte("rules\n"), 0644); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("hook-task")
	t.Setenv("INBOX_WORKSPACE", p.Root)
	t.Setenv("INBOX_TASK_DIR", taskDir)
	t.Setenv("INBOX_LANGUAGE", "zh")
	t.Setenv("INBOX_GOAL", "ship-v2")

	var out bytes.Buffer
	if err := HandleHook(p, "session-start", strings.NewReader("{}"), &out); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal hook output: %v (%s)", err, out.String())
	}
	if len(payload.InjectSteps) != 1 {
		t.Fatalf("expected 1 inject step, got %d", len(payload.InjectSteps))
	}
	msg := payload.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.Contains(msg, "GOAL=ship-v2") {
		t.Fatalf("session-start systemMessage missing GOAL: %q", msg)
	}
}

func TestClassifyOnceStripsFrontmatterFromPrompt(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	capturedPath := filepath.Join(p.Root, "captured-prompt.txt")
	fake := filepath.Join(p.Root, "fake-agy-classifier.go")
	const source = `package main
import("fmt";"os")
func main(){
	args := os.Args[1:]
	for i, a := range args {
		if a == "-p" && i+1 < len(args) {
			_ = os.WriteFile(os.Getenv("CAPTURE_PATH"), []byte(args[i+1]), 0600)
		}
	}
	fmt.Print("{\"response\":\"{\\\"slug\\\":\\\"check-cost-spike\\\",\\\"project\\\":\\\"design\\\"}\"}")
}
`
	if err := os.WriteFile(fake, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(p.Root, "classifier")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", binary, fake).CombinedOutput(); err != nil {
		t.Fatalf("build fake: %v %s", err, output)
	}
	t.Setenv("CAPTURE_PATH", capturedPath)
	cfg := settings.Defaults()
	cfg.DefaultExecutor = "agy"
	cfg.Projects = map[string]string{"design": p.Root}
	engine := cfg.Engines["agy"]
	engine.Command = binary
	cfg.Engines["agy"] = engine

	raw := "---\neffort: \"high\"\nengine: \"agy\"\nmodel: \"gemini-4-neon\"\nproject: \"auto\"\n---\n查一下测试环境成本\n"
	got, err := classifyOnce(context.Background(), p, cfg, raw, true, true, false, "")
	if err != nil || got.Slug != "check-cost-spike" || got.Project != "design" {
		t.Fatalf("classifyOnce: %+v, err=%v", got, err)
	}
	captured, err := os.ReadFile(capturedPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(captured), "effort:") || strings.Contains(string(captured), "gemini-4-neon") {
		t.Fatalf("classifier prompt leaked frontmatter: %q", string(captured))
	}
	if !strings.Contains(string(captured), "<<<\n查一下测试环境成本\n>>>") {
		t.Fatalf("classifier prompt missing clean user body: %q", string(captured))
	}
}

func TestQuoteHookArgCrossPlatform(t *testing.T) {
	if got := quoteHookArg("/Users/alice/my inbox/bin", "darwin"); got != `'/Users/alice/my inbox/bin'` {
		t.Fatalf("unix quote mismatch: %q", got)
	}
	if got := quoteHookArg("it's", "linux"); got != `'it'\''s'` {
		t.Fatalf("unix single-quote escape mismatch: %q", got)
	}
	if got := quoteHookArg(`C:\Program Files\inbox\inbox.exe`, "windows"); got != `"C:\Program Files\inbox\inbox.exe"` {
		t.Fatalf("windows quote mismatch: %q", got)
	}
	if got := quoteHookArg(`C:\inbox\`, "windows"); got != `"C:\inbox\\"` {
		t.Fatalf("windows trailing backslash mismatch: %q", got)
	}
}

func TestHandleHookIgnoresNestedChildConversationRound1(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "AGENTS.md"), []byte("rules\n"), 0644); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("nested-hook-r1")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INBOX_WORKSPACE", p.Root)
	t.Setenv("INBOX_TASK_DIR", taskDir)
	t.Setenv("INBOX_LANGUAGE", "en")
	t.Setenv("INBOX_ROUND_ID", "2026-12-07T13:00:00Z")
	t.Setenv("INBOX_SESSION_ID", "")

	// 1. Parent claims ownership on first SessionStart.
	var parentStart bytes.Buffer
	if err := HandleHook(p, "session-start", strings.NewReader(`{"conversationId":"parent-conv"}`), &parentStart); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(parentStart.String(), "[INBOX_TASK]") {
		t.Fatalf("parent session-start should receive [INBOX_TASK], got: %s", parentStart.String())
	}

	// 2. Nested child with a different conversationId is passed through on all 3 hooks.
	var childStart bytes.Buffer
	if err := HandleHook(p, "session-start", strings.NewReader(`{"conversationId":"child-conv"}`), &childStart); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(childStart.String()) != "{}" {
		t.Fatalf("nested child session-start should pass through {}, got: %s", childStart.String())
	}

	var childStop bytes.Buffer
	if err := HandleHook(p, "stop", strings.NewReader(`{"conversationId":"child-conv"}`), &childStop); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(childStop.String()) != "{}" {
		t.Fatalf("nested child stop should pass through {}, got: %s", childStop.String())
	}

	var childPre bytes.Buffer
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"conversationId":"child-conv","toolCall":{"name":"invoke_subagent"}}`), &childPre); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(childPre.String(), `"decision":"allow"`) {
		t.Fatalf("nested child pre-tool-use should allow, got: %s", childPre.String())
	}

	// 3. Parent is still enforced on pre-tool-use, while stop passes through without blocking.
	var parentStop bytes.Buffer
	if err := HandleHook(p, "stop", strings.NewReader(`{"conversationId":"parent-conv"}`), &parentStop); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(parentStop.String()) != "{}" {
		t.Fatalf("parent stop should pass through {}, got: %s", parentStop.String())
	}

	var parentPre bytes.Buffer
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"conversationId":"parent-conv","toolCall":{"name":"invoke_subagent"}}`), &parentPre); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(parentPre.String(), `"decision":"deny"`) {
		t.Fatalf("parent pre-tool-use should deny invoke_subagent, got: %s", parentPre.String())
	}
}

func TestHandleHookIgnoresNestedChildAndStaleRound(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "AGENTS.md"), []byte("rules\n"), 0644); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("nested-hook-r2")
	if err := workspace.WriteMeta(taskDir, workspace.Meta{
		RoundID:   "2026-12-07T13:10:00Z",
		SessionID: "parent-conv",
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INBOX_WORKSPACE", p.Root)
	t.Setenv("INBOX_TASK_DIR", taskDir)
	t.Setenv("INBOX_LANGUAGE", "en")
	t.Setenv("INBOX_ROUND_ID", "2026-12-07T13:10:00Z")
	t.Setenv("INBOX_SESSION_ID", "parent-conv")

	// Nested child during Round 2+ is passed through on pre-tool-use.
	var childPre bytes.Buffer
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"conversationId":"child-conv","toolCall":{"name":"invoke_subagent"}}`), &childPre); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(childPre.String(), `"decision":"allow"`) {
		t.Fatalf("nested child pre-tool-use on resumed round should allow, got: %s", childPre.String())
	}

	// Parent on current round is enforced on pre-tool-use.
	var parentPre bytes.Buffer
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"conversationId":"parent-conv","toolCall":{"name":"invoke_subagent"}}`), &parentPre); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(parentPre.String(), `"decision":"deny"`) {
		t.Fatalf("parent pre-tool-use on resumed round should deny, got: %s", parentPre.String())
	}

	// Orphaned process carrying a previous round's INBOX_ROUND_ID is ignored.
	t.Setenv("INBOX_ROUND_ID", "2026-12-07T13:00:00Z")
	var stalePre bytes.Buffer
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"conversationId":"parent-conv","toolCall":{"name":"invoke_subagent"}}`), &stalePre); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stalePre.String(), `"decision":"allow"`) {
		t.Fatalf("stale round pre-tool-use should allow, got: %s", stalePre.String())
	}
}

func TestCleanInboxEnvStripsRoundAndSessionIDs(t *testing.T) {
	cleaned := cleanInboxEnv([]string{
		"PATH=/usr/bin",
		"INBOX_TASK_DIR=/tmp/task",
		"INBOX_ROUND_ID=r1",
		"INBOX_SESSION_ID=s1",
		"KEEP_ME=1",
	})
	joined := strings.Join(cleaned, "\n")
	if strings.Contains(joined, "INBOX_") {
		t.Fatalf("cleanInboxEnv leaked INBOX_* vars: %v", cleaned)
	}
	if !strings.Contains(joined, "PATH=/usr/bin") || !strings.Contains(joined, "KEEP_ME=1") {
		t.Fatalf("cleanInboxEnv dropped non-inbox vars: %v", cleaned)
	}
}

func TestSyncManagedAgentsMDRespectsExistingBoundaryAndRefreshesContract(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	contractPath := filepath.Join(p.Root, "settings", "contract.md")
	if err := os.WriteFile(contractPath, []byte("# Contract\n\n## Surfaces\n\nRead-only summary ($100).\n"), 0600); err != nil {
		t.Fatal(err)
	}
	agentsPath := filepath.Join(p.Root, "AGENTS.md")

	// Startup sync (createIfMissing=false) must not create AGENTS.md if absent.
	if err := syncManagedAgentsMD(p, cfg, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(agentsPath); !os.IsNotExist(err) {
		t.Fatalf("expected AGENTS.md to stay absent, err=%v", err)
	}

	// Startup sync must not modify an unmanaged AGENTS.md.
	if err := os.WriteFile(agentsPath, []byte("# User Notes\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := syncManagedAgentsMD(p, cfg, false); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(agentsPath)
	if string(raw) != "# User Notes\n" {
		t.Fatalf("unmanaged AGENTS.md was modified: %q", string(raw))
	}

	// When an Inbox-managed block exists, startup sync refreshes it verbatim
	// (including literal '$' characters) while preserving user prose outside markers.
	initial := "# User Notes\n\n" + managedAgentsStart + "\nold contract\n" + managedAgentsEnd + "\n"
	if err := os.WriteFile(agentsPath, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}
	if err := syncManagedAgentsMD(p, cfg, false); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(updated)
	if !strings.HasPrefix(text, "# User Notes\n\n") {
		t.Fatalf("user prose outside managed markers was lost: %q", text)
	}
	if !strings.Contains(text, "## Surfaces") || !strings.Contains(text, "($100)") {
		t.Fatalf("managed block was not refreshed with updated contract: %q", text)
	}
}
