package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestSessionReceiptReplacesStaleInfoAndPreservesReply(t *testing.T) {
	cfg := settings.Defaults()
	cfg.Language = "en"
	meta := workspace.Meta{Engine: "codex", Model: "normal-model", ActiveModel: "active-model", SessionID: "id", Quota: json.RawMessage(`{"primary":{"used_percent":25,"window_minutes":300}}`), Usage: json.RawMessage(`{"input_tokens":3,"output_tokens":2}`)}
	input := workspace.Receipt("review", "en", "Done\n\n## Session\n\nUser authored context") + "unsent reply\n"
	got := sessionReceipt(input, t.TempDir(), cfg, meta)
	got = sessionReceipt(got, t.TempDir(), cfg, meta)
	if strings.Contains(got, "<!-- inbox-session:") || strings.Count(got, "\n## Session\n") != 2 || !strings.Contains(got, "User authored context") || !strings.Contains(got, `model: "normal-model"`) || !strings.Contains(got, "- Quota: 5h: 75% left\n") || strings.Contains(got, "input_tokens") || strings.Contains(got, "Session ID") || !strings.Contains(got, "\n\nProgress: [progress.log]") || strings.Index(got, "[progress.log]") > strings.Index(got, "[chat.md]") {
		t.Fatal(got)
	}
	// Legacy HTML comment markers are stripped cleanly on refresh.
	legacyInput := "---\nstatus: review\n---\n## Summary\n\nDone\n\n<!-- inbox-session:start -->\n## Session\n\n- Agent / Model: `codex` · `old-model`\n<!-- inbox-session:end -->\n\n## Your reply\n"
	refreshedLegacy := sessionReceipt(legacyInput, t.TempDir(), cfg, meta)
	if strings.Contains(refreshedLegacy, "<!-- inbox-session:") || strings.Contains(refreshedLegacy, "old-model") || strings.Count(refreshedLegacy, "\n## Session\n") != 1 {
		t.Fatalf("legacy session markers were not cleaned up:\n%s", refreshedLegacy)
	}
	_, reply := workspace.SplitAnswer(got)
	if reply != "unsent reply" {
		t.Fatal(reply)
	}
	meta.Quota = nil
	got = sessionReceipt(got, t.TempDir(), cfg, meta)
	if strings.Contains(got, "75%") || strings.Contains(got, "Quota:") || strings.Contains(got, "Unavailable for this round") {
		t.Fatal(got)
	}
	// While running, hide terminal resume and session ID (pointless while active).
	runningInput := workspace.Receipt("running", "en", "Running")
	cfg.Projects = map[string]string{"demo": "/tmp/demo"}
	meta.Project = "demo"
	runningGot := sessionReceipt(runningInput, t.TempDir(), cfg, meta)
	if strings.Contains(runningGot, "Continue in terminal") || strings.Contains(runningGot, "Session ID") || strings.Contains(runningGot, "Quota:") {
		t.Fatalf("running receipt should omit resume/session-id/empty-quota:\n%s", runningGot)
	}
	idleInput := workspace.Receipt("review", "en", "Done")
	idleGot := sessionReceipt(idleInput, t.TempDir(), cfg, meta)
	if !strings.Contains(idleGot, "\n\nContinue in terminal:\n\n```sh\n") || strings.Contains(idleGot, "Session ID") {
		t.Fatalf("idle receipt should include fenced resume command without session id line:\n%s", idleGot)
	}
	if !strings.HasSuffix(idleGot, "## Reply\n\n") {
		t.Fatalf("idle receipt should leave a blank line below the reply heading:\n%q", idleGot)
	}

	// High-context / long-round sessions show a compact hint only when idle and open.
	normalMeta := workspace.Meta{Engine: "agy", ContextTokens: 90_000, Round: 3}
	if got := sessionReceipt(idleInput, t.TempDir(), cfg, normalMeta); strings.Contains(got, "command: compact") {
		t.Fatalf("normal context should not show compact hint:\n%s", got)
	}
	highMeta := workspace.Meta{Engine: "agy", ContextTokens: 240_000, Round: 6}
	if got := sessionReceipt(idleInput, t.TempDir(), cfg, highMeta); !strings.Contains(got, "Context window: 240K (high context") {
		t.Fatalf("high token context should show compact hint:\n%s", got)
	}
	highRoundMeta := workspace.Meta{Engine: "agy", ContextTokens: 80_000, Round: 16}
	if got := sessionReceipt(idleInput, t.TempDir(), cfg, highRoundMeta); !strings.Contains(got, "Context window: 80K (high context") {
		t.Fatalf("high round count should show compact hint:\n%s", got)
	}
	if got := sessionReceipt(runningInput, t.TempDir(), cfg, highMeta); strings.Contains(got, "command: compact") {
		t.Fatalf("running receipt should not show compact hint:\n%s", got)
	}
	closedInput := workspace.Receipt("closed", "en", "Done")
	if got := sessionReceipt(closedInput, t.TempDir(), cfg, highMeta); strings.Contains(got, "command: compact") {
		t.Fatalf("closed receipt should not show compact hint:\n%s", got)
	}
}

func TestQuotaOnlyCurrentSessionAndRound(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions")
	os.MkdirAll(dir, 0700)
	start := time.Now().UTC().Truncate(time.Second)
	makeEvent := func(at time.Time, used int) string {
		return `{"timestamp":"` + at.Format(time.RFC3339Nano) + `","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":` + strconv.Itoa(used) + `,"window_minutes":300}}}}` + "\n"
	}
	os.WriteFile(filepath.Join(dir, "rollout-current.jsonl"), []byte(makeEvent(start.Add(-time.Hour), 8)+makeEvent(start.Add(time.Second), 2)), 0600)
	os.WriteFile(filepath.Join(dir, "rollout-other.jsonl"), []byte(makeEvent(start.Add(time.Second), 9)), 0600)
	metrics, err := readRoundCodexMetrics(home, workspace.Meta{SessionID: "current", Started: start.Format(time.RFC3339)})
	if err != nil || !strings.Contains(string(metrics.Quota), `"used_percent":2`) {
		t.Fatalf("%s %v", metrics.Quota, err)
	}
	metrics, err = readRoundCodexMetrics(home, workspace.Meta{SessionID: "missing", Started: start.Format(time.RFC3339)})
	if err != nil || len(metrics.Quota) > 0 {
		t.Fatalf("%s %v", metrics.Quota, err)
	}
}

func TestSyncTaskModelAndEffortFromReceiptFrontmatter(t *testing.T) {
	root := t.TempDir()
	paths := workspace.New(root)
	if err := os.MkdirAll(filepath.Join(root, "settings"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "gemini-flash", ReasoningEffort: "high"}
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "gpt-5-mini", ReasoningEffort: "medium"}
	cfg.Engines["pi"] = settings.Engine{Command: "pi", Model: "deepseek-flash"}
	if err := settings.Save(paths, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.QuietSeconds = 0

	taskDir := paths.Task("sync-demo")
	_ = os.MkdirAll(filepath.Join(taskDir, ".run"), 0700)
	receiptPath := filepath.Join(taskDir, "receipt.md")
	svc := &Service{paths: paths, config: cfg, active: map[string]*process{}}
	meta := workspace.Meta{
		Engine: "agy", Model: "gemini-flash", Effort: "high",
		ActiveModel: "gemini-flash", ActiveEffort: "high", SessionID: "sess-keep",
		ReceiptEngine: "agy", ReceiptModel: "gemini-flash", ReceiptEffort: "high",
	}
	_ = workspace.WriteMeta(taskDir, meta)
	task := workspace.Task{ID: "sync-demo", Path: taskDir, Status: "needs-you", Meta: meta}

	syncDoc := func(m *workspace.Meta, fm map[string]string, job *process) (bool, string) {
		t.Helper()
		doc := workspace.Document(fm, "## 结论\n\nReady.\n\n## 你的答复\n")
		if err := os.WriteFile(receiptPath, []byte(doc), 0644); err != nil {
			t.Fatal(err)
		}
		handled, err := svc.syncTaskModel(cfg, task, taskDir, m, doc, job)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(receiptPath)
		if err != nil {
			t.Fatal(err)
		}
		return handled, string(raw)
	}

	// 1. Legacy receipt without effort key must not trigger spurious sync.
	if handled, _ := syncDoc(&meta, map[string]string{"status": "needs-you", "engine": "agy", "model": "gemini-flash"}, nil); handled || meta.Effort != "high" || meta.SessionID != "sess-keep" {
		t.Fatalf("legacy receipt unexpectedly changed meta: handled=%t meta=%+v", handled, meta)
	}

	// 2. Idle effort change keeps SessionID and normalizes casing.
	if handled, raw := syncDoc(&meta, map[string]string{"status": "needs-you", "engine": "agy", "model": "gemini-flash", "effort": "MEDIUM"}, nil); handled || meta.Effort != "medium" || meta.ActiveEffort != "medium" || meta.ReceiptEffort != "medium" || meta.SessionID != "sess-keep" {
		t.Fatalf("idle effort change mismatch: handled=%t meta=%+v\n%s", handled, meta, raw)
	} else if fm, _ := workspace.ReadDocument(raw); fm["effort"] != "medium" {
		t.Fatalf("expected normalized effort in receipt frontmatter: fm=%+v\n%s", fm, raw)
	}

	// 3. Clearing effort resets to engine default.
	if handled, _ := syncDoc(&meta, map[string]string{"status": "needs-you", "engine": "agy", "model": "gemini-flash", "effort": ""}, nil); handled || meta.Effort != "high" || meta.ReceiptEffort != "high" {
		t.Fatalf("expected effort reset to high: handled=%t meta=%+v", handled, meta)
	}

	// 4. Engine switch inherits new engine default model & effort and clears SessionID.
	if handled, raw := syncDoc(&meta, map[string]string{"status": "needs-you", "engine": "codex", "model": "gemini-flash", "effort": "high"}, nil); handled || meta.Engine != "codex" || meta.Model != "gpt-5-mini" || meta.Effort != "medium" || meta.SessionID != "" {
		t.Fatalf("engine switch mismatch: handled=%t meta=%+v", handled, meta)
	} else if fm, _ := workspace.ReadDocument(raw); fm["engine"] != "codex" || fm["model"] != "gpt-5-mini" {
		t.Fatalf("unexpected receipt frontmatter: %+v", fm)
	}

	// 5. Running effort switch interrupts active job, preserves SessionID, and queues restart.
	meta.SessionID = "codex-thread-1"
	_ = workspace.WriteMeta(taskDir, meta)
	cancelled := false
	job := &process{cancel: func() { cancelled = true }, state: &eventState{answer: "keep going"}}
	svc.active[task.ID] = job
	if handled, _ := syncDoc(&meta, map[string]string{"status": "running", "engine": "codex", "model": "gpt-5-mini", "effort": "xhigh"}, job); !handled || !cancelled || !job.interrupted || meta.Effort != "xhigh" || meta.SessionID != "codex-thread-1" || meta.Pending != "keep going" {
		t.Fatalf("running effort switch mismatch: cancelled=%t meta=%+v", cancelled, meta)
	}

	// 6. Running engine/model shorthand switch interrupts and queues restart.
	meta.Pending = ""
	cancelled = false
	job2 := &process{cancel: func() { cancelled = true }, state: &eventState{answer: "continue with fix"}}
	svc.active[task.ID] = job2
	if handled, _ := syncDoc(&meta, map[string]string{"status": "running", "engine": "codex", "model": "agy/gemini-flash", "effort": "xhigh"}, job2); !handled || !cancelled || !job2.interrupted || meta.Engine != "agy" || meta.Model != "gemini-flash" || meta.Pending != "continue with fix" {
		t.Fatalf("running engine/model switch mismatch: cancelled=%t meta=%+v", cancelled, meta)
	}

	// 7. Invalid engine and invalid effort move to needs-you and revert frontmatter.
	if handled, raw := syncDoc(&meta, map[string]string{"status": "needs-you", "engine": "nonexistent", "model": "gemini-flash"}, nil); !handled || workspace.Status(raw) != "needs-you" || !strings.Contains(raw, "nonexistent") {
		t.Fatalf("invalid engine did not produce needs-you error:\n%s", raw)
	}
	if handled, raw := syncDoc(&meta, map[string]string{"status": "needs-you", "engine": "agy", "model": "gemini-flash", "effort": "bogus"}, nil); !handled || workspace.Status(raw) != "needs-you" || !strings.Contains(raw, "bogus") {
		t.Fatalf("invalid effort did not produce needs-you error:\n%s", raw)
	} else if fm, _ := workspace.ReadDocument(raw); fm["effort"] != meta.Effort {
		t.Fatalf("invalid effort was not reverted: fm=%+v meta=%+v", fm, meta)
	}

	// 8. Engine with empty default effort (pi) does not spuriously trigger when global config changes.
	metaPi := workspace.Meta{Engine: "pi", Model: "deepseek-flash", ReceiptEngine: "pi", ReceiptModel: "deepseek-flash"}
	cfg.Engines["pi"] = settings.Engine{Command: "pi", Model: "deepseek-flash", ReasoningEffort: "low"}
	if handled, _ := syncDoc(&metaPi, map[string]string{"status": "needs-you", "engine": "pi", "model": "deepseek-flash", "effort": ""}, nil); handled || metaPi.Effort != "" {
		t.Fatalf("unexpected sync on unchanged empty pi effort: handled=%t meta=%+v", handled, metaPi)
	}
}

func TestPublicReceiptUsesPortableLinks(t *testing.T) {
	input := workspace.Receipt("review", "en", "[proof](file:///tmp/proof.md)")
	got := sessionReceipt(input, t.TempDir(), settings.Defaults(), workspace.Meta{})
	for _, want := range []string{"[proof](file:///tmp/proof.md)", "[progress.log](.run/progress.log)", "[chat.md](.run/chat.md)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in receipt: %s", want, got)
		}
	}
	if strings.Contains(got, "vscode://") {
		t.Fatal("editor-specific link in public receipt", got)
	}

	wsTask := workspace.New(t.TempDir()).Task("demo-task")
	gotWS := sessionReceipt(input, wsTask, settings.Defaults(), workspace.Meta{})
	for _, want := range []string{"[progress.log](/.inbox/tasks/demo-task/.run/progress.log)", "[chat.md](/.inbox/tasks/demo-task/.run/chat.md)"} {
		if !strings.Contains(gotWS, want) {
			t.Fatalf("missing workspace-root-relative link %q in receipt: %s", want, gotWS)
		}
	}
	if strings.Contains(gotWS, "vscode://") {
		t.Fatal("editor-specific link in workspace receipt", gotWS)
	}
}

func TestReceiptUpdatedUsesPlainLocalFormatAcrossTransitions(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.Notifications = false

	taskDir := p.Task("fmt-check")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{Engine: "agy", Model: "gemini-4-neon", Effort: "xhigh", Round: 1}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	if err := workspace.AtomicWrite(receiptPath, []byte(workspace.Receipt("running", cfg.Language, "正在执行。")), 0644); err != nil {
		t.Fatal(err)
	}

	assertPlainUpdated := func(label string, raw []byte) string {
		t.Helper()
		fm, _ := workspace.ReadDocument(string(raw))
		updated := fm["updated"]
		if updated == "" {
			t.Fatalf("%s: missing updated frontmatter:\n%s", label, raw)
		}
		if strings.ContainsAny(updated, "T+Z") {
			t.Fatalf("%s: updated must not contain RFC3339 T/+offset/Z: %q", label, updated)
		}
		if _, err := time.ParseInLocation(workspace.TimestampLayout, updated, time.Local); err != nil {
			t.Fatalf("%s: updated %q does not match %q: %v", label, updated, workspace.TimestampLayout, err)
		}
		return updated
	}

	svc := &Service{paths: p}

	// 1. acceptReceipt stamps plain local updated and normalizes any RFC3339 updated written by an agent.
	draftPath := filepath.Join(taskDir, ".run", "next-receipt.md")
	agentDraft := "---\nstatus: review\nupdated: \"2026-11-26T16:57:03+08:00\"\n---\n## 结论\n\n已完成。\n\n## 你的答复\n"
	if err := workspace.AtomicWrite(draftPath, []byte(agentDraft), 0600); err != nil {
		t.Fatal(err)
	}
	if ok := svc.acceptReceipt(taskDir, cfg, meta, draftPath, []byte(agentDraft), "agy"); !ok {
		t.Fatal("acceptReceipt returned false")
	}
	acceptedRaw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	acceptedUpdated := assertPlainUpdated("acceptReceipt", acceptedRaw)

	// 2. refreshSessionReceipt preserves the stamped updated value idempotently.
	if err := refreshSessionReceipt(taskDir, cfg, meta); err != nil {
		t.Fatal(err)
	}
	refreshedRaw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := assertPlainUpdated("refreshSessionReceipt", refreshedRaw); got != acceptedUpdated {
		t.Fatalf("refreshSessionReceipt changed updated from %q to %q", acceptedUpdated, got)
	}

	// 3. setStatus (non-running, e.g. closed) writes plain local updated.
	if err := svc.setStatus(taskDir, cfg, "closed", "已归档。", true); err != nil {
		t.Fatal(err)
	}
	closedRaw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	assertPlainUpdated("setStatus(closed)", closedRaw)
	if !strings.Contains(string(closedRaw), "## 结论\n\n> 状态：已归档。\n\n") {
		t.Fatalf("expected blank lines around status note, got:\n%s", closedRaw)
	}

	// Repeated status transition replaces the note cleanly without stacking blank lines.
	if err := svc.setStatus(taskDir, cfg, "later", "已暂缓。", true); err != nil {
		t.Fatal(err)
	}
	laterRaw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(laterRaw), "## 结论\n\n> 状态：已暂缓。\n\n") || strings.Contains(string(laterRaw), "已归档。") {
		t.Fatalf("expected replaced status note with clean spacing, got:\n%s", laterRaw)
	}

	// 4. setStatus (running) writes plain local updated.
	if err := svc.setStatus(taskDir, cfg, "running", "正在执行。", true); err != nil {
		t.Fatal(err)
	}
	runningRaw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	assertPlainUpdated("setStatus(running)", runningRaw)
}
