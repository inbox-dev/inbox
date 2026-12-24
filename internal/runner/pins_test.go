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
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestPinAndIdeaBuiltInWorkflowRouting(t *testing.T) {
	// NativeSlashCommands=true (e.g. agy) and false (e.g. codex) must BOTH expand
	// /pin and /idea into Inbox's built-in fixed workflows rather than forwarding raw.
	for _, native := range []bool{true, false} {
		caps := executor.Capabilities{NativeSlashCommands: native}
		routedPin, slashPin, allowSwarm, err := routePromptSlashCommand(t.TempDir(), "/pin /tmp/2027-plan.xlsx 整理为团队目标", caps, "zh")
		if err != nil || slashPin != "/pin" || allowSwarm {
			t.Fatalf("native=%v /pin route failed: slash=%q swarm=%v err=%v", native, slashPin, allowSwarm, err)
		}
		for _, want := range []string{"Standing Pin Workflow", "pin upsert", "pin remove", "/tmp/2027-plan.xlsx"} {
			if !strings.Contains(routedPin, want) {
				t.Fatalf("native=%v /pin workflow missing %q:\n%s", native, want, routedPin)
			}
		}

		routedIdea, slashIdea, _, err := routePromptSlashCommand(t.TempDir(), "/idea 以后给 JForce 补重试", caps, "zh")
		if err != nil || slashIdea != "/idea" {
			t.Fatalf("native=%v /idea route failed: slash=%q err=%v", native, slashIdea, err)
		}
		for _, want := range []string{"Trigger Idea Workflow", "idea upsert", "以后给 JForce 补重试"} {
			if !strings.Contains(routedIdea, want) {
				t.Fatalf("native=%v /idea workflow missing %q:\n%s", native, want, routedIdea)
			}
		}
	}

	// Frontmatter `command: pin` on a receipt combines with reply body as `pin: <note>`.
	if got := workspace.CombineCommandAndBody("pin", "仅限 justco 项目组"); got != "pin: 仅限 justco 项目组" {
		t.Fatalf("CombineCommandAndBody(pin, note) = %q, want %q", got, "pin: 仅限 justco 项目组")
	}
}

func TestParseReplyCommandPinVariants(t *testing.T) {
	cases := []struct {
		raw      string
		wantCmd  replyCommand
		wantNote string
	}{
		{"pin", cmdPin, ""},
		{"  PIN  ", cmdPin, ""},
		{"/pin", cmdPin, ""},
		{"pin: PropTech 2027 goals", cmdPin, "PropTech 2027 goals"},
		{"pin：全年团队目标仅限 JustCo", cmdPin, "全年团队目标仅限 JustCo"},
		{"/pin keep aligned on W8 deadline", cmdPin, "keep aligned on W8 deadline"},
		{"pin this button to the header", cmdNone, ""},
	}
	for _, tc := range cases {
		if got := parseReplyCommand(tc.raw); got != tc.wantCmd {
			t.Errorf("parseReplyCommand(%q) = %q, want %q", tc.raw, got, tc.wantCmd)
		}
		if note, _ := extractPinReply(tc.raw); note != tc.wantNote {
			t.Errorf("extractPinReply(%q) = %q, want %q", tc.raw, note, tc.wantNote)
		}
	}
}

func TestPinReplyClosesImmediatelyAndExtractsScopedPinWithoutWakingMainSession(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	fakeSrc := filepath.Join(binDir, "fake_codex.go")
	fakeBin := filepath.Join(binDir, "fake-codex")
	if runtime.GOOS == "windows" {
		fakeBin += ".exe"
	}
	src := `package main
import (
	"io"
	"os"
)
func main() {
	outPath := ""
	for i := 0; i < len(os.Args)-1; i++ {
		if os.Args[i] == "-o" {
			outPath = os.Args[i+1]
		}
	}
	in, _ := io.ReadAll(os.Stdin)
	if outPath == "" {
		_ = os.WriteFile(os.Getenv("MAIN_RUN_MARKER"), []byte("main-session-ran"), 0600)
		os.Exit(1)
	}
	if cap := os.Getenv("PROMPT_CAPTURE"); cap != "" {
		_ = os.WriteFile(cap, in, 0600)
	}
	resp := "{\"id\":\"proptech-2027-goals\",\"scope\":[\"justco\",\"j-ai\",\"unknown-proj\"],\"when\":\"规划排期或评估 JustCo 需求优先级时\",\"what\":\"PropTech 2027 年度目标与 90 项路线图（含 W8 CoCo 硬截止）\",\"source\":\"/projects/justco/artifacts/proptech-2027-goals.md\"}"
	_ = os.WriteFile(outPath, []byte(resp), 0600)
}
`
	if err := os.WriteFile(fakeSrc, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", fakeBin, fakeSrc).CombinedOutput(); err != nil {
		t.Fatalf("build fake: %v %s", err, out)
	}

	mainMarker := filepath.Join(t.TempDir(), "main-ran")
	promptCapture := filepath.Join(t.TempDir(), "prompt.txt")
	t.Setenv("MAIN_RUN_MARKER", mainMarker)
	t.Setenv("PROMPT_CAPTURE", promptCapture)

	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.QuietSeconds = 1
	cfg.Projects = map[string]string{"justco": p.Root, "j-ai": p.Root, "varden": p.Root}
	engine := cfg.Engines["codex"]
	engine.Command = fakeBin
	cfg.Engines["codex"] = engine
	cfgBytes, _ := json.MarshalIndent(cfg, "", "  ")
	if err := workspace.AtomicWrite(p.Config(), cfgBytes, 0600); err != nil {
		t.Fatal(err)
	}

	taskDir := p.Task("proptech-2027-plan")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	_ = workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte("整理 PropTech 2027 团队年度目标\n"), 0644)
	receipt := "---\nstatus: \"needs-you\"\nproject: \"justco\"\nupdated: \"2026-12-24 10:00:00\"\n---\n## 摘要\n\n已整理 2027 目标正本。\n\n## 回复\n\npin：2027 团队目标长期对齐\n"
	_ = workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(receipt), 0644)
	old := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(filepath.Join(taskDir, "receipt.md"), old, old)
	_ = workspace.WriteMeta(taskDir, workspace.Meta{
		Title:     "proptech-2027-plan",
		Project:   "justco",
		SessionID: "existing-session",
		Artifacts: []string{"/projects/justco/artifacts/proptech-2027-goals.md"},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	if err := Run(ctx, p, true); err != nil {
		t.Fatalf("Run once failed: %v", err)
	}

	if _, err := os.Stat(mainMarker); err == nil {
		t.Fatal("pin command must NOT wake the main agent session")
	}
	rawReceipt, _ := os.ReadFile(filepath.Join(taskDir, "receipt.md"))
	if workspace.Status(string(rawReceipt)) != "closed" {
		t.Fatalf("expected closed status after pin, got:\n%s", rawReceipt)
	}
	meta, _ := workspace.ReadMeta(taskDir)
	if meta.Keep == nil || meta.Keep.Kind != "pin" || meta.Keep.Status != "done" || meta.Keep.CardID != "proptech-2027-goals" {
		t.Fatalf("unexpected pin Keep metadata: %+v", meta.Keep)
	}
	pins, err := workspace.ReadPins(p.PinsFile())
	if err != nil || len(pins) != 1 {
		t.Fatalf("expected 1 pin in pins.md, got %+v err=%v", pins, err)
	}
	if pins[0].ID != "proptech-2027-goals" || strings.Join(pins[0].Scope, ",") != "justco,j-ai" || pins[0].Source != "/projects/justco/artifacts/proptech-2027-goals.md" {
		t.Fatalf("unexpected extracted pin: %+v", pins[0])
	}
	capturedPrompt, _ := os.ReadFile(promptCapture)
	if !strings.Contains(string(capturedPrompt), "User focus note: 2027 团队目标长期对齐") {
		t.Fatalf("extractor prompt missing user focus note:\n%s", capturedPrompt)
	}
}

func TestPinScopeFirewallZeroCrossTalkAndProactiveRoundOneInjection(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.Local)
	if _, _, err := workspace.UpsertPin(p, workspace.PinCard{
		ID:     "proptech-2027-goals",
		Scope:  []string{"justco", "j-ai"},
		When:   "规划排期或评估 JustCo 需求时",
		What:   "PropTech 2027 目标与 90 项路线图（含 W8 CoCo SG 硬截止）",
		Source: "/projects/justco/artifacts/proptech-2027-goals.md",
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := workspace.UpsertPin(p, workspace.PinCard{
		ID:     "year-end-reflection-2026",
		When:   "陷入焦虑或想开新仓库逃避笨拙阶段时",
		What:   "行动前先自问是否真刚需并守住小家边界",
		Source: "/.inbox/tasks/pending-abc/receipt.md",
	}, now); err != nil {
		t.Fatal(err)
	}

	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"justco": p.Root, "j-ai": p.Root, "varden": p.Root}

	// 1. Out-of-scope project ("varden"): catalog hides scoped work pin, AND even if
	// classifier erroneously returns "proptech-2027-goals", Go code hard-blocks it!
	vardenPrompt := buildClassificationPrompt(p, cfg, []string{"justco", "j-ai", "varden"}, false, false, true, "varden", "Fix audio CPU spike")
	if strings.Contains(vardenPrompt, "proptech-2027-goals") {
		t.Fatalf("varden classification prompt must not include JustCo-scoped pin:\n%s", vardenPrompt)
	}
	if !strings.Contains(vardenPrompt, "year-end-reflection-2026") {
		t.Fatalf("varden classification prompt should still include global pin for semantic check:\n%s", vardenPrompt)
	}
	vardenTask := p.Task("fix-varden-cpu")
	_ = os.MkdirAll(filepath.Join(vardenTask, ".run"), 0700)
	vardenMeta := workspace.Meta{Project: "varden", Naming: &workspace.PendingNaming{MatchIdeas: true}}
	if err := applyResolvedNaming(p, vardenTask, cfg, &vardenMeta, classification{
		MatchedPins: []string{"proptech-2027-goals"}, // adversarial false positive
	}); err != nil {
		t.Fatal(err)
	}
	if len(vardenMeta.MatchedPins) != 0 {
		t.Fatalf("varden task must hard-block JustCo pin, got %+v", vardenMeta.MatchedPins)
	}

	// 2. In-scope project ("j-ai"): scoped work pin attaches deterministically even if
	// classifier returned no matched_pins (so off-plan requests still get course-correction!).
	jaiTask := p.Task("adhoc-community-script")
	_ = os.MkdirAll(filepath.Join(jaiTask, ".run"), 0700)
	jaiMeta := workspace.Meta{Project: "j-ai", Naming: &workspace.PendingNaming{MatchIdeas: true}}
	if err := applyResolvedNaming(p, jaiTask, cfg, &jaiMeta, classification{}); err != nil {
		t.Fatal(err)
	}
	if len(jaiMeta.MatchedPins) != 1 || jaiMeta.MatchedPins[0] != "proptech-2027-goals" {
		t.Fatalf("j-ai task must deterministically attach in-scope pin, got %+v", jaiMeta.MatchedPins)
	}

	// 3. Round 1 SessionStart injects [PINNED_ANCHORS] with absolute source & course-correction guidance...
	t.Setenv("INBOX_WORKSPACE", p.Root)
	t.Setenv("INBOX_TASK_DIR", jaiTask)
	t.Setenv("INBOX_LANGUAGE", "zh")
	t.Setenv("INBOX_SESSION_ID", "")
	var outRound1 bytes.Buffer
	if err := HandleHook(p, "session-start", strings.NewReader("{}"), &outRound1); err != nil {
		t.Fatal(err)
	}
	wantAbs := filepath.Join(p.Root, "projects", "justco", "artifacts", "proptech-2027-goals.md")
	for _, want := range []string{"[PINNED_ANCHORS]", "course-correction", "proptech-2027-goals", wantAbs} {
		if !strings.Contains(outRound1.String(), want) {
			t.Fatalf("Round 1 SessionStart missing %q:\n%s", want, outRound1.String())
		}
	}

	// ...and Resume round does NOT re-inject [PINNED_ANCHORS].
	t.Setenv("INBOX_SESSION_ID", "sess-123")
	var outResume bytes.Buffer
	if err := HandleHook(p, "session-start", strings.NewReader("{}"), &outResume); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(outResume.String(), "[PINNED_ANCHORS]") {
		t.Fatalf("Resume SessionStart must NOT re-inject [PINNED_ANCHORS]:\n%s", outResume.String())
	}

	// 4. Switching project from j-ai to varden drops JustCo pin and keeps global pin.
	switched := reconcilePinsForProjectSwitch(p, []string{"proptech-2027-goals", "year-end-reflection-2026"}, "varden")
	if len(switched) != 1 || switched[0] != "year-end-reflection-2026" {
		t.Fatalf("reconcilePinsForProjectSwitch(j-ai -> varden) = %+v, want [year-end-reflection-2026]", switched)
	}

	// 5. Receipt renders pinned anchors link cleanly in ZH and EN.
	baseReceipt := workspace.Document(map[string]string{"status": "needs-you"}, "Done.\n\n## Reply\n\n")
	renderedZH := sessionReceipt(baseReceipt, jaiTask, settings.Config{Language: "zh"}, workspace.Meta{
		MatchedPins: []string{"proptech-2027-goals"},
	})
	if !strings.Contains(renderedZH, "- 置顶对齐：[proptech-2027-goals](/projects/pins.md#proptech-2027-goals)") {
		t.Fatalf("ZH receipt missing pinned anchors line:\n%s", renderedZH)
	}
	renderedEN := sessionReceipt(baseReceipt, jaiTask, settings.Config{Language: "en"}, workspace.Meta{
		MatchedPins: []string{"proptech-2027-goals"},
	})
	if !strings.Contains(renderedEN, "- Pinned anchors: [proptech-2027-goals](/projects/pins.md#proptech-2027-goals)") {
		t.Fatalf("EN receipt missing pinned anchors line:\n%s", renderedEN)
	}
}
