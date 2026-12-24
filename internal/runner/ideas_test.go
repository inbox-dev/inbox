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

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestParseReplyCommandKeepVariants(t *testing.T) {
	cases := []struct {
		raw      string
		wantCmd  replyCommand
		wantNote string
	}{
		{"keep", cmdKeep, ""},
		{"  KEEP  ", cmdKeep, ""},
		{"idea", cmdKeep, ""},
		{"keep: sales offboarding fallback", cmdKeep, "sales offboarding fallback"},
		{"keep：销售离职兜底方案", cmdKeep, "销售离职兜底方案"},
		{"idea: defer sandbox runtime", cmdKeep, "defer sandbox runtime"},
		{"存底", cmdNone, ""},
		{"记下", cmdNone, ""},
		{"存底：销售离职兜底方案", cmdNone, ""},
		{"记下: 之后改 JForce 池子要用", cmdNone, ""},
		{"keep working on this task", cmdNone, ""},
		{"存底方案先帮我实现一下", cmdNone, ""},
	}
	for _, tc := range cases {
		gotCmd := parseReplyCommand(tc.raw)
		if gotCmd != tc.wantCmd {
			t.Errorf("parseReplyCommand(%q) = %q, want %q", tc.raw, gotCmd, tc.wantCmd)
		}
		gotNote, _ := extractKeepReply(tc.raw)
		if gotNote != tc.wantNote {
			t.Errorf("extractKeepReply(%q) = %q, want %q", tc.raw, gotNote, tc.wantNote)
		}
	}
}

func TestKeepReplyClosesImmediatelyAndExtractsIdeaWithoutWakingMainSession(t *testing.T) {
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
	"strings"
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
	resp := "{\"id\":\"sales-offboarding-fallback\",\"project\":\"j-ai\",\"when\":\"配置 JForce 销售池或处理销售离职/请假时\",\"what\":\"多市场销售离职与 OOO 兜底 5 步设计\"}"
	if strings.Contains(string(in), "v2 update") {
		resp = "{\"id\":\"sales-offboarding-fallback\",\"project\":\"j-ai\",\"when\":\"配置 JForce 销售池或处理销售离职/请假时\",\"what\":\"多市场销售离职与 OOO 兜底 5 步设计（v2）\"}"
	}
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
	cfg.Projects = map[string]string{"justco": p.Root, "j-ai": p.Root}
	engine := cfg.Engines["codex"]
	engine.Command = fakeBin
	cfg.Engines["codex"] = engine
	cfgBytes, _ := json.MarshalIndent(cfg, "", "  ")
	if err := workspace.AtomicWrite(p.Config(), cfgBytes, 0600); err != nil {
		t.Fatal(err)
	}

	taskDir := p.Task("query-india-vietnam-sales")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte("查一下印度和越南销售人数\n"), 0644); err != nil {
		t.Fatal(err)
	}
	receipt := "---\nstatus: \"needs-you\"\nproject: \"justco\"\nupdated: \"2026-12-15 11:11:13\"\n---\n## 摘要\n\n5 块销售离职与请假兜底设计：JForce SSOT + 空池降级 + 三级兜底链 + OOO 规则 + 健康巡检。\n\n## 回复\n\nkeep：销售离职兜底方案\n"
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(receipt), 0644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(filepath.Join(taskDir, "receipt.md"), old, old)
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Title: "query-india-vietnam-sales", Project: "justco", SessionID: "existing-391k-session"}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	if err := Run(ctx, p, true); err != nil {
		t.Fatalf("Run once failed: %v", err)
	}

	if _, err := os.Stat(mainMarker); err == nil {
		t.Fatal("keep command must NOT wake the main agent session")
	}
	rawReceipt, err := os.ReadFile(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	if workspace.Status(string(rawReceipt)) != "closed" {
		t.Fatalf("expected closed status after keep, got:\n%s", rawReceipt)
	}
	meta, err := workspace.ReadMeta(taskDir)
	if err != nil || meta.Keep == nil || meta.Keep.Status != "done" || meta.Keep.CardID != "sales-offboarding-fallback" {
		t.Fatalf("unexpected Keep metadata: %+v err=%v", meta.Keep, err)
	}
	cards, err := workspace.ReadIdeas(p.IdeasFile())
	if err != nil || len(cards) != 1 {
		t.Fatalf("expected 1 trigger card in projects/ideas.md, got %+v err=%v", cards, err)
	}
	if cards[0].ID != "sales-offboarding-fallback" || cards[0].Project != "j-ai" || cards[0].Source != "/.inbox/tasks/query-india-vietnam-sales/receipt.md" {
		t.Fatalf("unexpected extracted card: %+v", cards[0])
	}
	capturedPrompt, _ := os.ReadFile(promptCapture)
	if !strings.Contains(string(capturedPrompt), "User focus note: 销售离职兜底方案") {
		t.Fatalf("extractor prompt missing inline focus note:\n%s", capturedPrompt)
	}

	// Second keep on the same topic updates the existing card in place instead of duplicating.
	taskDir2 := p.Task("sales-fallback-v2")
	if err := os.MkdirAll(filepath.Join(taskDir2, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	_ = workspace.AtomicWrite(filepath.Join(taskDir2, "request.md"), []byte("v2 update for sales fallback\n"), 0644)
	receipt2 := "---\nstatus: \"needs-you\"\nproject: \"j-ai\"\nupdated: \"2026-12-15 12:00:00\"\n---\n## 摘要\n\nv2 update 销售离职兜底方案。\n\n## 回复\n\nkeep\n"
	_ = workspace.AtomicWrite(filepath.Join(taskDir2, "receipt.md"), []byte(receipt2), 0644)
	_ = os.Chtimes(filepath.Join(taskDir2, "receipt.md"), old, old)
	_ = workspace.WriteMeta(taskDir2, workspace.Meta{Title: "sales-fallback-v2", Project: "j-ai"})
	if err := Run(ctx, p, true); err != nil {
		t.Fatalf("second Run once failed: %v", err)
	}
	cards, err = workspace.ReadIdeas(p.IdeasFile())
	if err != nil || len(cards) != 1 || !strings.Contains(cards[0].What, "v2") || cards[0].Source != "/.inbox/tasks/sales-fallback-v2/receipt.md" {
		t.Fatalf("expected in-place upsert on second keep, got %+v err=%v", cards, err)
	}
}

func TestPreStartIdeaMatchingAndRoundOneOnlyInjection(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 11, 0, 0, 0, time.Local)
	if _, err := workspace.UpsertIdea(p, workspace.IdeaCard{
		ID:      "sales-offboarding-fallback",
		Project: "j-ai",
		When:    "涉及 JForce 销售池配置、销售离职/请假、或印度/越南新市场上线时",
		What:    "多市场销售离职与 OOO 兜底 5 步设计",
		Source:  "/.inbox/tasks/pending-abc/receipt.md",
	}, now, 30, 60); err != nil {
		t.Fatal(err)
	}

	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"j-ai": p.Root}

	// Even when project is explicitly pinned and slug is explicit, HasActiveIdeas triggers pre-start matching.
	fm := map[string]string{"project": "j-ai", "slug": "configure-in-pool"}
	_, _, naming := planIntakeNaming(p.Root, cfg, fm, "帮我配印度市场 JForce 销售池", filepath.Join(p.Root, "new.md"), "configure-in-pool", "configure-in-pool", "", true, workspace.HasActiveIdeas(p))
	if naming == nil || !naming.MatchIdeas || !naming.BlocksStart() {
		t.Fatalf("expected pre-start idea matching to block start, got %+v", naming)
	}

	// Classification prompt includes active ideas and anti-project-only rule.
	prompt := buildClassificationPrompt(p, cfg, []string{"j-ai"}, false, false, true, "j-ai", "帮我配印度市场 JForce 销售池")
	for _, want := range []string{"matched_ideas", "sales-offboarding-fallback", "NEVER match merely because the project name is the same"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("classification prompt missing %q:\n%s", want, prompt)
		}
	}

	// parseClassification accepts ideas-only response and skips empty {} examples.
	parsed, err := parseClassification([]byte("example: {}\n{\"matched_ideas\":[\"sales-offboarding-fallback\"]}"), cfg, false, false, true)
	if err != nil || len(parsed.MatchedIdeas) != 1 || parsed.MatchedIdeas[0] != "sales-offboarding-fallback" {
		t.Fatalf("parseClassification ideas-only failed: %+v err=%v", parsed, err)
	}

	// applyResolvedNaming records matched ideas and increments matched_count.
	taskDir := p.Task("configure-in-pool")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{Project: "j-ai", Naming: naming}
	if err := applyResolvedNaming(p, taskDir, cfg, &meta, parsed); err != nil {
		t.Fatal(err)
	}
	if len(meta.MatchedIdeas) != 1 || meta.MatchedIdeas[0] != "sales-offboarding-fallback" {
		t.Fatalf("expected MatchedIdeas stored in meta, got %+v", meta.MatchedIdeas)
	}
	cards, _ := workspace.ReadIdeas(p.IdeasFile())
	if len(cards) != 1 || cards[0].MatchedCount != 1 {
		t.Fatalf("expected matched_count incremented to 1, got %+v", cards)
	}

	// SessionStart hook injects [RELATED_IDEAS] on Round 1 (empty INBOX_SESSION_ID)...
	t.Setenv("INBOX_WORKSPACE", p.Root)
	t.Setenv("INBOX_TASK_DIR", taskDir)
	t.Setenv("INBOX_LANGUAGE", "zh")
	t.Setenv("INBOX_SESSION_ID", "")
	var outRound1 bytes.Buffer
	if err := HandleHook(p, "session-start", strings.NewReader("{}"), &outRound1); err != nil {
		t.Fatal(err)
	}
	wantAbs := filepath.Join(p.Root, ".inbox", "tasks", "pending-abc", "receipt.md")
	if !strings.Contains(outRound1.String(), "[RELATED_IDEAS]") || !strings.Contains(outRound1.String(), wantAbs) {
		t.Fatalf("Round 1 SessionStart missing [RELATED_IDEAS] or abs source %q:\n%s", wantAbs, outRound1.String())
	}

	// ...and does NOT re-inject on Resume rounds (non-empty INBOX_SESSION_ID).
	t.Setenv("INBOX_SESSION_ID", "existing-session-id")
	var outResume bytes.Buffer
	if err := HandleHook(p, "session-start", strings.NewReader("{}"), &outResume); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(outResume.String(), "[RELATED_IDEAS]") {
		t.Fatalf("Resume SessionStart must NOT re-inject [RELATED_IDEAS]:\n%s", outResume.String())
	}
}

func TestSessionReceiptRendersMatchedIdeasLinks(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	if _, err := workspace.UpsertIdea(p, workspace.IdeaCard{
		ID:   "active-idea",
		When: "when active",
		What: "active summary",
	}, now, 30, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.UpsertIdea(p, workspace.IdeaCard{
		ID:   "retired-idea",
		When: "when retired",
		What: "retired summary",
	}, now, 30, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.RetireIdea(p, "retired-idea", "graduated", now); err != nil {
		t.Fatal(err)
	}

	taskDir := p.Task("demo-matched-ideas")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	baseReceipt := workspace.Document(map[string]string{"status": "needs-you"}, "Done.\n\n## Reply\n\n")

	cfgEN := settings.Config{Language: "en"}
	renderedEN := sessionReceipt(baseReceipt, taskDir, cfgEN, workspace.Meta{
		MatchedIdeas: []string{"active-idea", "retired-idea", "deleted-idea"},
	})
	for _, want := range []string{
		"- Matched ideas: ",
		"[active-idea](/projects/ideas.md#active-idea)",
		"[retired-idea](/projects/ideas-cold.md#retired-idea)",
		"`deleted-idea`",
	} {
		if !strings.Contains(renderedEN, want) {
			t.Fatalf("EN receipt missing %q:\n%s", want, renderedEN)
		}
	}

	cfgZH := settings.Config{Language: "zh"}
	cfgZH.Language = "zh"
	renderedZH := sessionReceipt(baseReceipt, taskDir, cfgZH, workspace.Meta{
		MatchedIdeas: []string{"active-idea"},
	})
	if !strings.Contains(renderedZH, "- 命中触发记忆：[active-idea](/projects/ideas.md#active-idea)") {
		t.Fatalf("ZH receipt missing localized matched ideas line:\n%s", renderedZH)
	}

	renderedEmpty := sessionReceipt(baseReceipt, taskDir, cfgEN, workspace.Meta{})
	if strings.Contains(renderedEmpty, "Matched ideas:") {
		t.Fatalf("receipt with no matched ideas must omit the line:\n%s", renderedEmpty)
	}
}
