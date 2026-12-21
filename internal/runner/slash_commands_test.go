package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestParseLeadingSlashCommandIgnoresUnixPaths(t *testing.T) {
	cases := []struct {
		in       string
		wantName string
		wantArgs string
		wantOK   bool
	}{
		{"/goal finish the refactor", "goal", "finish the refactor", true},
		{"  /SWARM split across 2 workers\nline 2", "swarm", "split across 2 workers\nline 2", true},
		{"/Users/novicelee/pro/inbox/README.md", "", "", false},
		{"/tmp/file.txt check this", "", "", false},
		{"hello /goal not leading", "", "", false},
		{"/123 invalid", "", "", false},
	}
	for _, tc := range cases {
		name, args, ok := parseLeadingSlashCommand(tc.in)
		if ok != tc.wantOK || name != tc.wantName || args != tc.wantArgs {
			t.Errorf("parseLeadingSlashCommand(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.in, name, args, ok, tc.wantName, tc.wantArgs, tc.wantOK)
		}
	}
}

func TestRoutePromptSlashCommandNativeAndFallback(t *testing.T) {
	ws := t.TempDir()
	skillDir := filepath.Join(ws, "settings", "skills", "custom-audit")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("# Custom Audit\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Native slash engine passes through verbatim and enables swarm only for /swarm.
	routed, active, allowSwarm, err := routePromptSlashCommand(ws, "/swarm split work", executor.Capabilities{NativeSlashCommands: true}, "en")
	if err != nil || routed != "/swarm split work" || active != "/swarm" || !allowSwarm {
		t.Fatalf("native /swarm = (%q, %q, %v, %v)", routed, active, allowSwarm, err)
	}
	routed, active, allowSwarm, err = routePromptSlashCommand(ws, "/goal verify build", executor.Capabilities{NativeSlashCommands: true}, "en")
	if err != nil || routed != "/goal verify build" || active != "/goal" || allowSwarm {
		t.Fatalf("native /goal = (%q, %q, %v, %v)", routed, active, allowSwarm, err)
	}

	// Non-native engine: installed skill rewrites to SKILL.md instruction.
	routed, active, _, err = routePromptSlashCommand(ws, "/custom-audit check auth", executor.Capabilities{}, "en")
	if err != nil || active != "/custom-audit" || !strings.Contains(routed, skillFile) || !strings.Contains(routed, "check auth") {
		t.Fatalf("fallback skill = (%q, %q, %v)", routed, active, err)
	}
	// Non-native engine: /swarm falls back to Inbox subtasks.
	routed, active, allowSwarm, err = routePromptSlashCommand(ws, "/swarm check modules", executor.Capabilities{}, "en")
	if err != nil || active != "/swarm" || allowSwarm || !strings.Contains(routed, "INBOX_BIN spawn") {
		t.Fatalf("fallback /swarm = (%q, %q, %v, %v)", routed, active, allowSwarm, err)
	}
	// Non-native engine: /goal fails fast with clear message.
	if _, _, _, err = routePromptSlashCommand(ws, "/goal overnight", executor.Capabilities{}, "en"); err == nil || !strings.Contains(err.Error(), "/goal") {
		t.Fatalf("expected unsupported error for /goal on non-native engine, got %v", err)
	}
}

func TestInjectProjectSwitchedNoticePreservesLeadingSlash(t *testing.T) {
	got := injectProjectSwitchedNotice("/goal fix tests\n", "[Project switched]")
	if !strings.HasPrefix(got, "/goal fix tests") || !strings.Contains(got, "[Project switched]") {
		t.Fatalf("expected leading slash preserved, got %q", got)
	}
	plain := injectProjectSwitchedNotice("regular prompt\n", "[Project switched]")
	if !strings.HasPrefix(plain, "[Project switched]") {
		t.Fatalf("expected prefix for plain prompt, got %q", plain)
	}
}

func TestPreToolUseAllowsSwarmOnlyWhenExplicitlyEnabled(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	taskDir := p.Task("task-swarm-allow")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INBOX_TASK_DIR", taskDir)
	t.Setenv("INBOX_WORKSPACE", root)
	t.Setenv("INBOX_ALLOW_NATIVE_SWARM", "1")

	var out bytes.Buffer
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"swarm"}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"allow"`) {
		t.Fatalf("expected swarm allowed when INBOX_ALLOW_NATIVE_SWARM=1, got %s", out.String())
	}

	out.Reset()
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"invoke_subagent"}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"deny"`) {
		t.Fatalf("expected invoke_subagent still denied, got %s", out.String())
	}
}

func TestParseReplySlashControlAliases(t *testing.T) {
	cases := map[string]replyCommand{
		"/stop":                    cmdStop,
		"/close":                   cmdClose,
		"/later":                   cmdLater,
		"/now":                     cmdNow,
		"/restore":                 cmdRestore,
		"/keep":                    cmdKeep,
		"/keep note":               cmdKeep,
		"/compact":                 cmdCompact,
		"/compact 这个命令干嘛的":         cmdNone,
		"/model":                   cmdModel,
		"/model foo":               cmdModel,
		"/model agy/gemini-4-neon": cmdModel,
		"/model /effort这个没有必要写":    cmdNone,
		"/model foo bar":           cmdNone,
		"/effort":                  cmdEffort,
		"/effort high":             cmdEffort,
		"/effort 这个怎么配":            cmdNone,
	}
	for in, want := range cases {
		if got := parseReplyCommand(in); got != want {
			t.Errorf("parseReplyCommand(%q) = %q, want %q", in, got, want)
		}
	}
	if payload, ok := extractKeepReply("/keep remember this"); !ok || payload != "remember this" {
		t.Fatalf("extractKeepReply(/keep) = (%q, %v)", payload, ok)
	}
}

func TestSessionReceiptRendersSlashModeAndSwarmSnapshot(t *testing.T) {
	agyHome := t.TempDir()
	t.Setenv("AGY_HOME", agyHome)
	convID := "conv-receipt-swarm"
	swarmDir := filepath.Join(agyHome, "brain", convID, ".system_generated", "swarm")
	if err := os.MkdirAll(swarmDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(swarmDir, "plan.json"), []byte(`{"goal":{"title":"Slash support","line":"Wire routing and receipts"},"tasks":{"router":"Build router"}}`), 0644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	taskDir := workspace.New(root).Task("t-slash")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	meta := workspace.Meta{
		Engine:           "agy",
		SessionID:        convID,
		ActiveSlash:      "/swarm",
		ExpandedCommands: []string{"/swarm"},
		Steps:            7,
	}
	receipt := workspace.Document(map[string]string{"status": "needs-you"}, "## 摘要\n\n完成。\n\n## 回复\n\n")
	rendered := sessionReceipt(receipt, taskDir, cfg, meta)
	for _, want := range []string{"指令模式：`/swarm` · 已步进 7 步", "Swarm 协同：Slash support", "`router` — Build router"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected receipt to contain %q, got:\n%s", want, rendered)
		}
	}
}
