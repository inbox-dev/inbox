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
	if strings.Count(got, "<!-- inbox-session:start -->") != 1 || !strings.Contains(got, "User authored context") || !strings.Contains(got, "active-model") || !strings.Contains(got, "75%") || !strings.Contains(got, "input_tokens 3") || !strings.Contains(got, "Progress: [progress.log]") || strings.Index(got, "[progress.log]") > strings.Index(got, "[chat.md]") {
		t.Fatal(got)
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
	if strings.Contains(runningGot, "Terminal resume") || strings.Contains(runningGot, "Session ID") || strings.Contains(runningGot, "Quota:") {
		t.Fatalf("running receipt should omit resume/session-id/empty-quota:\n%s", runningGot)
	}
	idleInput := workspace.Receipt("review", "en", "Done")
	idleGot := sessionReceipt(idleInput, t.TempDir(), cfg, meta)
	if !strings.Contains(idleGot, "Terminal resume:") || !strings.Contains(idleGot, "Session ID: `id`") {
		t.Fatalf("idle receipt should include resume command and session id:\n%s", idleGot)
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

func TestSyncTaskModelFromReceiptFrontmatter(t *testing.T) {
	root := t.TempDir()
	paths := workspace.New(root)
	if err := os.MkdirAll(filepath.Join(root, "settings"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "gemini-pro"}
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "gpt-5"}
	if err := settings.Save(paths, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.QuietSeconds = 0

	taskDir := paths.Task("demo")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{
		Engine:        "agy",
		Model:         "gemini-pro",
		ActiveModel:   "gemini-pro",
		SessionID:     "sess-1",
		ReceiptEngine: "agy",
		ReceiptModel:  "gemini-pro",
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	// 1. User changes engine only -> switches to new engine's default model and clears SessionID.
	doc := workspace.Document(map[string]string{
		"status": "needs-you",
		"engine": "codex",
		"model":  "gemini-pro",
	}, "## 结论\n\nReady.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(doc), 0644); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: paths, config: cfg, active: map[string]*process{}}
	task := workspace.Task{ID: "demo", Path: taskDir, Status: "needs-you", Meta: meta}
	handled, err := svc.syncTaskModel(cfg, task, taskDir, &meta, doc, nil)
	if err != nil || handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	if meta.Engine != "codex" || meta.Model != "gpt-5" || meta.SessionID != "" {
		t.Fatalf("unexpected meta after engine switch: %+v", meta)
	}
	updatedReceipt, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	fm, _ := workspace.ReadDocument(string(updatedReceipt))
	if fm["engine"] != "codex" || fm["model"] != "gpt-5" {
		t.Fatalf("unexpected receipt frontmatter: %+v", fm)
	}

	// 2. User changes model to engine/model while running -> interrupts and queues restart.
	doc2 := workspace.Document(map[string]string{
		"status": "running",
		"engine": "codex",
		"model":  "agy/gemini-flash",
	}, "## 结论\n\nRunning.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(doc2), 0644); err != nil {
		t.Fatal(err)
	}
	cancelled := false
	job := &process{
		cancel: func() { cancelled = true },
		state:  &eventState{answer: "continue with fix"},
	}
	svc.active[task.ID] = job
	handled, err = svc.syncTaskModel(cfg, task, taskDir, &meta, doc2, job)
	if err != nil || !handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	if !cancelled || !job.interrupted {
		t.Fatalf("expected active job to be interrupted")
	}
	if meta.Engine != "agy" || meta.Model != "gemini-flash" || meta.Pending != "continue with fix" {
		t.Fatalf("unexpected meta after running switch: %+v", meta)
	}

	// 3. Invalid engine -> moves to needs-you with error and reverts frontmatter.
	doc3 := workspace.Document(map[string]string{
		"status": "needs-you",
		"engine": "nonexistent",
		"model":  "gemini-flash",
	}, "## 结论\n\nReady.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(doc3), 0644); err != nil {
		t.Fatal(err)
	}
	handled, err = svc.syncTaskModel(cfg, task, taskDir, &meta, doc3, nil)
	if err != nil || !handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	afterErr, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if workspace.Status(string(afterErr)) != "needs-you" || !strings.Contains(string(afterErr), "nonexistent") {
		t.Fatalf("expected needs-you error receipt, got:\n%s", afterErr)
	}
}

func TestSyncTaskEffortFromReceiptFrontmatter(t *testing.T) {
	root := t.TempDir()
	paths := workspace.New(root)
	if err := os.MkdirAll(filepath.Join(root, "settings"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "gemini-flash", ReasoningEffort: "high"}
	cfg.Language = "zh"
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "gpt-5-mini", ReasoningEffort: "medium"}
	cfg.Engines["pi"] = settings.Engine{Command: "pi", Model: "deepseek-flash"}
	if err := settings.Save(paths, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.QuietSeconds = 0

	taskDir := paths.Task("effort-demo")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{
		Engine:        "agy",
		Model:         "gemini-flash",
		Effort:        "high",
		ActiveModel:   "gemini-flash",
		ActiveEffort:  "high",
		SessionID:     "sess-keep",
		ReceiptEngine: "agy",
		ReceiptModel:  "gemini-flash",
		ReceiptEffort: "high",
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	svc := &Service{paths: paths, config: cfg, active: map[string]*process{}}
	task := workspace.Task{ID: "effort-demo", Path: taskDir, Status: "needs-you", Meta: meta}

	// 1. Legacy receipt without effort key must not trigger spurious sync.
	legacyDoc := workspace.Document(map[string]string{
		"status": "needs-you",
		"engine": "agy",
		"model":  "gemini-flash",
	}, "## 结论\n\nReady.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(legacyDoc), 0644); err != nil {
		t.Fatal(err)
	}
	handled, err := svc.syncTaskModel(cfg, task, taskDir, &meta, legacyDoc, nil)
	if err != nil || handled || meta.Effort != "high" || meta.SessionID != "sess-keep" {
		t.Fatalf("legacy receipt unexpectedly changed meta: handled=%t err=%v meta=%+v", handled, err, meta)
	}

	// 2. Idle effort change on agy updates meta and receipt while keeping SessionID.
	doc1 := workspace.Document(map[string]string{
		"status": "needs-you",
		"engine": "agy",
		"model":  "gemini-flash",
		"effort": "MEDIUM",
	}, "## 结论\n\nReady.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(doc1), 0644); err != nil {
		t.Fatal(err)
	}
	handled, err = svc.syncTaskModel(cfg, task, taskDir, &meta, doc1, nil)
	if err != nil || handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	if meta.Effort != "medium" || meta.ActiveEffort != "medium" || meta.ReceiptEffort != "medium" || meta.SessionID != "sess-keep" {
		t.Fatalf("unexpected meta after idle effort change: %+v", meta)
	}
	updated, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	fm, _ := workspace.ReadDocument(string(updated))
	if fm["effort"] != "medium" || !strings.Contains(string(updated), "推理 `medium`") && !strings.Contains(string(updated), "推理 medium") {
		t.Fatalf("unexpected receipt after effort update:\n%s", updated)
	}

	// 3. Clearing effort resets back to the engine default.
	doc2 := workspace.Document(map[string]string{
		"status": "needs-you",
		"engine": "agy",
		"model":  "gemini-flash",
		"effort": "",
	}, "## 结论\n\nReady.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(doc2), 0644); err != nil {
		t.Fatal(err)
	}
	handled, err = svc.syncTaskModel(cfg, task, taskDir, &meta, doc2, nil)
	if err != nil || handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	if meta.Effort != "high" || meta.ReceiptEffort != "high" {
		t.Fatalf("expected effort reset to engine default high, got: %+v", meta)
	}

	// 4. Switching engine without editing effort inherits new engine's default effort.
	doc3 := workspace.Document(map[string]string{
		"status": "needs-you",
		"engine": "codex",
		"model":  "gemini-flash",
		"effort": "high",
	}, "## 结论\n\nReady.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(doc3), 0644); err != nil {
		t.Fatal(err)
	}
	handled, err = svc.syncTaskModel(cfg, task, taskDir, &meta, doc3, nil)
	if err != nil || handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	if meta.Engine != "codex" || meta.Model != "gpt-5-mini" || meta.Effort != "medium" || meta.ReceiptEffort != "medium" || meta.SessionID != "" {
		t.Fatalf("expected codex default effort medium, got: %+v", meta)
	}

	// 5. Running effort switch interrupts active job and queues restart.
	meta.SessionID = "codex-thread-1"
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	doc4 := workspace.Document(map[string]string{
		"status": "running",
		"engine": "codex",
		"model":  "gpt-5-mini",
		"effort": "xhigh",
	}, "## 结论\n\nRunning.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(doc4), 0644); err != nil {
		t.Fatal(err)
	}
	cancelled := false
	job := &process{
		cancel: func() { cancelled = true },
		state:  &eventState{answer: "keep going"},
	}
	svc.active[task.ID] = job
	handled, err = svc.syncTaskModel(cfg, task, taskDir, &meta, doc4, job)
	if err != nil || !handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	if !cancelled || !job.interrupted || meta.Effort != "xhigh" || meta.SessionID != "codex-thread-1" || meta.Pending != "keep going" {
		t.Fatalf("unexpected state after running effort switch: cancelled=%t meta=%+v", cancelled, meta)
	}

	// 6. Invalid effort moves to needs-you and reverts frontmatter to last valid effort.
	doc5 := workspace.Document(map[string]string{
		"status": "needs-you",
		"engine": "codex",
		"model":  "gpt-5-mini",
		"effort": "bogus",
	}, "## 结论\n\nReady.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(doc5), 0644); err != nil {
		t.Fatal(err)
	}
	handled, err = svc.syncTaskModel(cfg, task, taskDir, &meta, doc5, nil)
	if err != nil || !handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	afterErr, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	fmErr, _ := workspace.ReadDocument(string(afterErr))
	if fmErr["status"] != "needs-you" || fmErr["effort"] != "xhigh" || !strings.Contains(string(afterErr), "bogus") {
		t.Fatalf("expected reverted needs-you receipt, got:\n%s", afterErr)
	}

	// 7. Engine with empty default effort (pi) does not spuriously trigger when global config changes.
	metaPi := workspace.Meta{
		Engine:        "pi",
		Model:         "deepseek-flash",
		Effort:        "",
		ReceiptEngine: "pi",
		ReceiptModel:  "deepseek-flash",
		ReceiptEffort: "",
	}
	cfg.Engines["pi"] = settings.Engine{Command: "pi", Model: "deepseek-flash", ReasoningEffort: "low"}
	docPi := workspace.Document(map[string]string{
		"status": "needs-you",
		"engine": "pi",
		"model":  "deepseek-flash",
		"effort": "",
	}, "## 结论\n\nReady.\n\n## 你的答复\n")
	if err := os.WriteFile(receiptPath, []byte(docPi), 0644); err != nil {
		t.Fatal(err)
	}
	handled, err = svc.syncTaskModel(cfg, task, taskDir, &metaPi, docPi, nil)
	if err != nil || handled || metaPi.Effort != "" {
		t.Fatalf("unexpected sync on unchanged empty pi effort: handled=%t err=%v meta=%+v", handled, err, metaPi)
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
