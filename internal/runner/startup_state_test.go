package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const agyRetryFakeSource = `package main
import("fmt";"os";"path/filepath";"time")
func main(){
 time.AfterFunc(15*time.Second, func(){ os.Exit(2) })
 task := os.Getenv("INBOX_TASK_DIR")
 if task == "" { os.Exit(3) }
 marker := filepath.Join(task, ".run", "attempt1.failed")
 if _, err := os.Stat(marker); os.IsNotExist(err) {
  _ = os.WriteFile(marker, []byte("1"), 0600)
  fmt.Fprintln(os.Stderr, "error: Eligibility check failed: Post \"https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist\": Service Unavailable")
  os.Exit(1)
 }
 fmt.Println("{\"event\":\"init\",\"conversation_id\":\"conv-retry-e2e\",\"init\":{\"model\":\"m\"}}")
 _ = os.WriteFile(filepath.Join(task, ".run", "connected.flag"), []byte("1"), 0600)
 gate1 := filepath.Join(task, ".run", "step.gate")
 for {
  if _, err := os.Stat(gate1); err == nil { break }
  time.Sleep(20 * time.Millisecond)
 }
 fmt.Println("{\"event\":\"step_update\",\"step_update\":{\"step_index\":1,\"state\":\"ACTIVE\",\"step_type\":\"tool\",\"tool_name\":\"read_file\"}}")
 _ = os.WriteFile(filepath.Join(task, ".run", "step.flag"), []byte("1"), 0600)
 gate2 := filepath.Join(task, ".run", "finish.gate")
 for {
  if _, err := os.Stat(gate2); err == nil { break }
  time.Sleep(20 * time.Millisecond)
 }
 fmt.Println("{\"event\":\"step_update\",\"step_update\":{\"step_index\":2,\"state\":\"DONE\",\"step_type\":\"agent_response\",\"text_delta\":\"Recovered and completed.\"}}")
 fmt.Println("{\"event\":\"result\",\"conversation_id\":\"conv-retry-e2e\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"Recovered and completed.\"}}")
}`

func TestStartupRetryThreeStageReceiptAndMetadataLifecycle(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("retry-stages")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: p, active: map[string]*process{}}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	roundID := "2026-12-30T16:33:00Z"
	meta := workspace.Meta{
		Engine:         "agy",
		Round:          1,
		RoundID:        roundID,
		RoundStarted:   roundID,
		RoundObjective: "把告警邮箱改成 waby",
		QueuedReplies:  []string{"顺便核对 prod 配置"},
		Runs:           []workspace.ExecutionRun{{RoundID: roundID, Engine: "agy", Started: roundID}},
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	initial := workspace.Receipt("running", "zh", "进行中。") + "用户正在打字的草稿\n"
	if err := workspace.AtomicWrite(receiptPath, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}

	// Stage 1: zero-step transient failure schedules retry and updates receipt with compact reason.
	err503 := `error: Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist": Service Unavailable`
	if err := os.WriteFile(filepath.Join(taskDir, ".run", "stderr.log"), []byte(err503+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if handled := svc.finishAgy(cfg, taskDir, "agy", filepath.Join(taskDir, ".run", "next-receipt.md"), meta, &eventState{answer: "continue", resume: true}, nil); handled {
		t.Fatal("expected finishAgy to ignore clean exit")
	}
	if handled := svc.finishAgy(cfg, taskDir, "agy", filepath.Join(taskDir, ".run", "next-receipt.md"), meta, &eventState{failed: err503, answer: "continue", resume: true}, nil); !handled {
		t.Fatal("expected finishAgy to schedule retry on 503")
	}
	raw, _ := os.ReadFile(receiptPath)
	stage1 := string(raw)
	for _, want := range []string{"启动连接波动（服务暂不可用 (503)）", "将在 5 秒后自动重试（第 1/3 次）", "本轮目标：把告警邮箱改成 waby", "顺便核对 prod 配置", "用户正在打字的草稿"} {
		if !strings.Contains(stage1, want) {
			t.Fatalf("stage 1 receipt missing %q:\n%s", want, stage1)
		}
	}
	if strings.Contains(stage1, "https://") {
		t.Fatalf("stage 1 receipt leaked raw URL:\n%s", stage1)
	}

	// Stage 2: dispatch renders reconnecting notice with compact reason.
	meta, err := workspace.ReadMeta(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	stage2 := buildInitialRunningConclusion("zh", meta.RoundObjective, meta.QueuedReplies, meta.AgyStartRetry)
	if !strings.Contains(stage2, "正在重新连接（第 1/3 次，上次：服务暂不可用 (503)）…") || strings.Contains(stage2, "https://") {
		t.Fatalf("unexpected stage 2 notice:\n%s", stage2)
	}
	if err := svc.writeRunningReceiptConclusion(taskDir, cfg, meta, stage2); err != nil {
		t.Fatal(err)
	}

	// Stage 3a: init confirms session -> transitions receipt ONCE to connected running notice
	// while keeping AgyStartRetry.Attempt intact until real execution starts.
	var synced streamStartSync
	svc.syncStreamStartState(taskDir, roundID, true, cfg, executor.TurnState{
		SessionID:        "conv-42",
		SessionConfirmed: true,
	}, false, &synced)

	raw, _ = os.ReadFile(receiptPath)
	stage3 := string(raw)
	for _, want := range []string{"进行中（第 1 次重试已连上）", "本轮目标：把告警邮箱改成 waby", "顺便核对 prod 配置", "用户正在打字的草稿"} {
		if !strings.Contains(stage3, want) {
			t.Fatalf("stage 3 receipt missing %q:\n%s", want, stage3)
		}
	}
	meta, _ = workspace.ReadMeta(taskDir)
	if meta.AgyStartRetry == nil || !meta.AgyStartRetry.Connected || meta.AgyStartRetry.Attempt != 1 {
		t.Fatalf("expected AgyStartRetry kept with Connected=true before execution start, got %+v", meta.AgyStartRetry)
	}
	if !meta.Runs[0].SessionConfirmed || meta.Runs[0].SessionID != "conv-42" {
		t.Fatalf("expected run session confirmed, got %+v", meta.Runs[0])
	}

	// Stage 3b: first step_update persists ExecutionStartedAt, clears AgyStartRetry,
	// and does NOT rewrite receipt.md a second time.
	past := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(receiptPath, past, past); err != nil {
		t.Fatal(err)
	}
	svc.syncStreamStartState(taskDir, roundID, true, cfg, executor.TurnState{
		SessionID:           "conv-42",
		SessionConfirmed:    true,
		ExecutionStartedAt:  "2026-12-30T16:33:10Z",
		ExecutionStartEvent: "step_update",
	}, false, &synced)

	info, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("receipt.md was unexpectedly rewritten on step_update after init: got %v, want %v", info.ModTime(), past)
	}
	meta, _ = workspace.ReadMeta(taskDir)
	if meta.AgyStartRetry != nil {
		t.Fatalf("expected AgyStartRetry cleared after execution start, got %+v", meta.AgyStartRetry)
	}
	if meta.ExecutionStartedAt != "2026-12-30T16:33:10Z" || meta.ExecutionStartEvent != "step_update" {
		t.Fatalf("expected top-level execution start persisted, got %+v", meta)
	}
	if meta.Runs[0].ExecutionStartedAt != "2026-12-30T16:33:10Z" || meta.Runs[0].ExecutionStartEvent != "step_update" {
		t.Fatalf("expected run execution start persisted, got %+v", meta.Runs[0])
	}
}

func TestStartupRetrySecondZeroStepFailureAfterInitIncrementsAttempt(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("retry-post-init-eof")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: p, active: map[string]*process{}}
	cfg := settings.Defaults()
	cfg.Language = "en"
	meta := workspace.Meta{
		Engine:         "agy",
		Round:          1,
		RoundObjective: "Check post-init drop",
		AgyStartRetry:  &workspace.AgyStartRetry{Attempt: 1, Reason: "503", Connected: true},
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	if err := workspace.AtomicWrite(receiptPath, []byte(workspace.Receipt("running", "en", "Running (connected on retry 1).")), 0644); err != nil {
		t.Fatal(err)
	}

	if handled := svc.finishAgy(cfg, taskDir, "agy", filepath.Join(taskDir, ".run", "next-receipt.md"), meta, &eventState{failed: "Post https://example.invalid: EOF"}, nil); !handled {
		t.Fatal("expected zero-step EOF after init to schedule next retry")
	}
	updated, _ := workspace.ReadMeta(taskDir)
	if updated.AgyStartRetry == nil || updated.AgyStartRetry.Attempt != 2 || updated.AgyStartRetry.Connected {
		t.Fatalf("expected attempt=2 connected=false, got %+v", updated.AgyStartRetry)
	}
	raw, _ := os.ReadFile(receiptPath)
	if !strings.Contains(string(raw), "Startup connection blip (connection closed (EOF)); retrying in 15s (attempt 2/3).") {
		t.Fatalf("unexpected retry 2 receipt:\n%s", raw)
	}
}

func TestNormalRoundPersistsExecutionStartWithoutRewritingReceipt(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("normal-round")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: p, active: map[string]*process{}}
	cfg := settings.Defaults()
	cfg.Language = "en"
	roundID := "2026-12-30T16:40:00Z"
	meta := workspace.Meta{
		Engine:       "codex",
		Round:        1,
		RoundID:      roundID,
		RoundStarted: roundID,
		Runs:         []workspace.ExecutionRun{{RoundID: roundID, Engine: "codex", Started: roundID}},
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	initial := workspace.Receipt("running", "en", "Running.")
	if err := workspace.AtomicWrite(receiptPath, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(receiptPath, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	var synced streamStartSync
	svc.syncStreamStartState(taskDir, roundID, false, cfg, executor.TurnState{
		SessionID:           "th-1",
		SessionConfirmed:    true,
		ExecutionStartedAt:  "2026-12-30T16:40:02Z",
		ExecutionStartEvent: "turn.started",
	}, false, &synced)

	info, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(stamp) {
		t.Fatalf("normal round receipt was unexpectedly rewritten: got %v, want %v", info.ModTime(), stamp)
	}
	meta, _ = workspace.ReadMeta(taskDir)
	if meta.ExecutionStartedAt != "2026-12-30T16:40:02Z" || meta.ExecutionStartEvent != "turn.started" || !meta.Runs[0].SessionConfirmed {
		t.Fatalf("expected execution start persisted on normal round, got %+v", meta)
	}
}

func TestLeavingRunningWithoutPrevReceiptStripsStaleRetryPlaceholder(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("close-mid-retry")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: p, active: map[string]*process{}}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	meta := workspace.Meta{
		Engine:         "agy",
		Round:          1,
		RoundObjective: "帮我看下 doing 哪些任务假死了",
		AgyStartRetry:  &workspace.AgyStartRetry{Attempt: 2, Reason: "Service Unavailable"},
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	runningDoc := workspace.Receipt("running", "zh", buildInitialRunningConclusion("zh", meta.RoundObjective, nil, meta.AgyStartRetry))
	if err := workspace.AtomicWrite(receiptPath, []byte(runningDoc), 0644); err != nil {
		t.Fatal(err)
	}

	if err := svc.setStatus(taskDir, cfg, "closed", "已归档。", true); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(receiptPath)
	closed := string(raw)
	if strings.Contains(closed, "正在重新连接") || strings.Contains(closed, "启动连接") {
		t.Fatalf("closed receipt retained stale retry notice:\n%s", closed)
	}
	if !strings.Contains(closed, "> 状态：已归档。") || !strings.Contains(closed, "> 本轮目标：帮我看下 doing 哪些任务假死了") {
		t.Fatalf("closed receipt missing status or objective:\n%s", closed)
	}

	// When prev-receipt.md exists (Round 2+), leaving running preserves previous round content.
	prevDoc := "---\nstatus: review\n---\n\n## 摘要\n\n第一轮完整结论。\n\n## 回复\n"
	if err := workspace.AtomicWrite(filepath.Join(taskDir, ".run", "prev-receipt.md"), []byte(prevDoc), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(receiptPath, []byte(runningDoc), 0644); err != nil {
		t.Fatal(err)
	}
	if err := svc.setStatus(taskDir, cfg, "needs-you", "已停止。", true); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(receiptPath)
	if !strings.Contains(string(raw), "第一轮完整结论。") || !strings.Contains(string(raw), "> 状态：已停止。") {
		t.Fatalf("expected prev-receipt content preserved on Round 2+ stop:\n%s", raw)
	}
}

func TestAgyStartupRetryEndToEndUpdatesReceiptAcrossStages(t *testing.T) {
	origDelays := agyStartRetryDelays
	agyStartRetryDelays = []time.Duration{120 * time.Millisecond, 200 * time.Millisecond, 300 * time.Millisecond}
	t.Cleanup(func() { agyStartRetryDelays = origDelays })

	root := t.TempDir()
	p := workspace.New(filepath.Join(root, "space"))
	t.Cleanup(func() { instance(p).stopAndDrain() })
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	binary := buildCachedFakeBinary(t, "fake-agy-retry-stages", agyRetryFakeSource)
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.DefaultExecutor = "agy"
	cfg.Projects["demo"] = project
	cfg.QuietSeconds = 1
	cfg.Unattended = true
	cfg.Notifications = false
	engine := cfg.Engines["agy"]
	engine.Command = binary
	cfg.Engines["agy"] = engine
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(p.Root, "new.md"), []byte("---\nproject: demo\n---\n验证重试状态切换\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ageFile(t, filepath.Join(p.Root, "new.md"))
	ctx := context.Background()
	if err := Tick(ctx, p); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d (%v)", len(tasks), err)
	}
	taskDir := tasks[0].Path
	receiptPath := filepath.Join(taskDir, "receipt.md")
	stepGate := filepath.Join(taskDir, ".run", "step.gate")
	finishGate := filepath.Join(taskDir, ".run", "finish.gate")
	t.Cleanup(func() {
		_ = os.WriteFile(stepGate, []byte("go"), 0600)
		_ = os.WriteFile(finishGate, []byte("go"), 0600)
	})

	// 1. Wait for attempt 1 to fail with 503 and render Stage 1 scheduled notice.
	waitForCondition(t, 8*time.Second, "stage 1 startup retry scheduled receipt", func() bool {
		raw, _ := os.ReadFile(receiptPath)
		return strings.Contains(string(raw), "启动连接波动（服务暂不可用 (503)）") && strings.Contains(string(raw), "第 1/3 次")
	})

	// 2. Drive ticks until backoff expires and retry 1 connects (init received).
	waitForCondition(t, 8*time.Second, "stage 3 connected after retry receipt", func() bool {
		_ = Tick(ctx, p)
		raw, _ := os.ReadFile(receiptPath)
		return strings.Contains(string(raw), "进行中（第 1 次重试已连上）")
	})

	// 3. Release step gate -> verify ExecutionStartedAt persisted and AgyStartRetry cleared.
	if err := os.WriteFile(stepGate, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 8*time.Second, "execution_started_at persisted in session.json", func() bool {
		meta, err := workspace.ReadMeta(taskDir)
		return err == nil && meta.ExecutionStartedAt != "" && meta.ExecutionStartEvent == "step_update" && meta.AgyStartRetry == nil
	})

	// 4. Release finish gate -> verify clean completion receipt.
	if err := os.WriteFile(finishGate, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 8*time.Second, "round completed after retry recovery", func() bool {
		_ = Tick(ctx, p)
		raw, _ := os.ReadFile(receiptPath)
		return workspace.Status(string(raw)) != "running" && strings.Contains(string(raw), "Recovered and completed.")
	})
}
