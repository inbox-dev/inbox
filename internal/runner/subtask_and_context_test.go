package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	agyexec "github.com/inbox-dev/inbox/internal/executor/agy"
	"github.com/inbox-dev/inbox/internal/plugins/dreaming"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestAgyParseStreamLineAggregatesStepUsageAndContext(t *testing.T) {
	var e agyexec.Executor
	var st executor.TurnState
	lines := []string{
		`{"event":"init","conversation_id":"conv-step-1"}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":5000,"cache_read_tokens":10000,"output_tokens":400,"thinking_tokens":150,"total_tokens":5400}}}`,
		// Duplicate DONE for same step_index should not double-count.
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":5000,"cache_read_tokens":10000,"output_tokens":400,"thinking_tokens":150,"total_tokens":5400}}}`,
		`{"event":"step_update","step_update":{"step_index":8,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":8000,"cache_read_tokens":180000,"output_tokens":600,"thinking_tokens":200,"total_tokens":8600}}}`,
	}
	for _, l := range lines {
		if err := e.ParseStreamLine([]byte(l), &st); err != nil {
			t.Fatalf("ParseStreamLine(%s): %v", l, err)
		}
	}
	if st.ContextTokens != 188000 {
		t.Fatalf("ContextTokens = %d, want 188000", st.ContextTokens)
	}
	if st.Steps != 9 {
		t.Fatalf("Steps = %d, want 9", st.Steps)
	}
	var got map[string]float64
	if err := json.Unmarshal(st.Usage, &got); err != nil {
		t.Fatalf("unmarshal usage %s: %v", st.Usage, err)
	}
	if got["input_tokens"] != 13000 || got["cache_read_tokens"] != 190000 || got["output_tokens"] != 1000 || got["thinking_tokens"] != 350 {
		t.Fatalf("unexpected aggregated usage: %+v", got)
	}
	// Final result.usage in agy is conversation-cumulative across all rounds;
	// keep per-round StepUsage totals and latest ContextTokens instead of overwriting.
	resLine := `{"event":"result","conversation_id":"conv-step-1","result":{"status":"SUCCESS","response":"ok","usage":{"input_tokens":3500000,"cache_read_tokens":100000000,"output_tokens":600000,"thinking_tokens":170000,"total_tokens":4100000}}}`
	if err := e.ParseStreamLine([]byte(resLine), &st); err != nil {
		t.Fatal(err)
	}
	if st.ContextTokens != 188000 {
		t.Fatalf("ContextTokens overwritten after result: %d", st.ContextTokens)
	}
	var after map[string]float64
	if err := json.Unmarshal(st.Usage, &after); err != nil {
		t.Fatalf("unmarshal usage after result %s: %v", st.Usage, err)
	}
	if after["input_tokens"] != 13000 || after["cache_read_tokens"] != 190000 || after["total_tokens"] != 14000 {
		t.Fatalf("cumulative result.usage overwrote per-round StepUsage: %+v", after)
	}

	// Fallback: when no step_update usage was emitted, result.usage populates both Usage and ContextTokens.
	var fallback executor.TurnState
	fallbackLine := `{"event":"result","conversation_id":"conv-step-2","result":{"status":"SUCCESS","response":"ok","usage":{"input_tokens":4000,"cache_read_tokens":16000,"output_tokens":250,"total_tokens":4250}}}`
	if err := e.ParseStreamLine([]byte(fallbackLine), &fallback); err != nil {
		t.Fatal(err)
	}
	if fallback.ContextTokens != 20000 || !strings.Contains(string(fallback.Usage), `"total_tokens":4250`) {
		t.Fatalf("fallback result.usage not applied: ctx=%d usage=%s", fallback.ContextTokens, fallback.Usage)
	}
}

func TestFinishAfterHandoffDoesNotRewriteReceipt(t *testing.T) {
	for _, engine := range []string{"agy", "codex"} {
		t.Run(engine, func(t *testing.T) {
			p := workspace.New(t.TempDir())
			if err := p.Ensure(); err != nil {
				t.Fatal(err)
			}
			cfg := settings.Defaults()
			cfg.Language = "zh"
			cfg.Notifications = false
			if err := settings.Save(p, cfg); err != nil {
				t.Fatal(err)
			}

			taskDir := p.Task("single-write-" + engine)
			if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
				t.Fatal(err)
			}
			initialMeta := workspace.Meta{
				Engine:        engine,
				Model:         "gemini-4-neon",
				ActiveModel:   "gemini-4-neon",
				Effort:        "xhigh",
				ActiveEffort:  "xhigh",
				Round:         10,
				Steps:         1129,
				ContextTokens: 257000,
				SessionID:     "sess-1",
				HandedBack:    true,
				HandoffStatus: "needs-you",
				PID:           99999,
				Usage:         json.RawMessage(`{"input_tokens":14000,"cache_read_tokens":1300000,"output_tokens":12000,"total_tokens":26000}`),
			}
			if err := workspace.WriteMeta(taskDir, initialMeta); err != nil {
				t.Fatal(err)
			}
			receiptPath := filepath.Join(taskDir, "receipt.md")
			initialDoc := sessionReceipt(workspace.Receipt("needs-you", "zh", "请确认下一步。"), taskDir, cfg, initialMeta)
			if err := workspace.AtomicWrite(receiptPath, []byte(initialDoc), 0644); err != nil {
				t.Fatal(err)
			}
			stamp := time.Now().Add(-30 * time.Second).Truncate(time.Second)
			if err := os.Chtimes(receiptPath, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			draftPath := filepath.Join(taskDir, ".run", "next-receipt.md")
			if err := os.WriteFile(draftPath, []byte("stale"), 0600); err != nil {
				t.Fatal(err)
			}

			svc := &Service{paths: p, active: map[string]*process{}}
			job := &process{}
			svc.active[filepath.Base(taskDir)] = job
			finalState := &eventState{
				completed:     true,
				session:       "sess-1",
				contextTokens: 266000,
				contextWindow: 1000000,
				steps:         1130,
				usage:         json.RawMessage(`{"input_tokens":20000,"cache_read_tokens":1500000,"output_tokens":13000,"total_tokens":33000}`),
			}
			svc.finish(context.Background(), cfg, taskDir, engine, finalState, nil, job)

			afterRaw, err := os.ReadFile(receiptPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(afterRaw) != initialDoc {
				t.Fatalf("receipt.md was rewritten after handoff:\n--- before ---\n%s\n--- after ---\n%s", initialDoc, afterRaw)
			}
			afterInfo, err := os.Stat(receiptPath)
			if err != nil {
				t.Fatal(err)
			}
			if !afterInfo.ModTime().Equal(stamp) {
				t.Fatalf("receipt.md ModTime changed after handoff: got %v, want %v", afterInfo.ModTime(), stamp)
			}
			meta, err := workspace.ReadMeta(taskDir)
			if err != nil {
				t.Fatal(err)
			}
			var savedUsage map[string]float64
			if err := json.Unmarshal(meta.Usage, &savedUsage); err != nil {
				t.Fatalf("unmarshal saved usage: %v", err)
			}
			if meta.PID != 0 || meta.ContextTokens != 266000 || meta.ContextWindow != 1000000 || meta.Steps != 1130 || savedUsage["total_tokens"] != 33000 {
				t.Fatalf("final metrics not persisted in session.json: %+v usage=%+v", meta, savedUsage)
			}
		})
	}
}

func TestCollectAgyQuotaSavesMetaWithoutRewritingRunningReceipt(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	taskDir := p.Task("quota-no-rewrite")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	roundID := "2026-12-02T13:30:00+08:00"
	meta := workspace.Meta{
		Engine:  "agy",
		Model:   "gemini-4-neon",
		RoundID: roundID,
		Runs:    []workspace.ExecutionRun{{RoundID: roundID, Engine: "agy", Started: roundID}},
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	initialDoc := sessionReceipt(workspace.Receipt("running", "zh", "正在执行。"), taskDir, cfg, meta)
	if err := workspace.AtomicWrite(receiptPath, []byte(initialDoc), 0644); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(receiptPath, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	quota := json.RawMessage(`{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.75}]}]}`)
	ch := make(chan agyQuotaResult, 1)
	ch <- agyQuotaResult{Quota: quota, At: "2026-12-02T13:30:05+08:00", Left: map[string]int{"5h": 75}}
	close(ch)

	svc := &Service{paths: p, active: map[string]*process{}}
	svc.collectAgyQuota(taskDir, roundID, ch)

	afterRaw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterRaw) != initialDoc {
		t.Fatalf("running receipt.md was rewritten by collectAgyQuota:\n%s", afterRaw)
	}
	afterInfo, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(stamp) {
		t.Fatalf("running receipt.md ModTime changed: got %v, want %v", afterInfo.ModTime(), stamp)
	}
	saved, err := workspace.ReadMeta(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := agyQuotaLeft(saved.Quota, "gemini-4-neon"); got["5h"] != 75 || saved.QuotaAt != "2026-12-02T13:30:05+08:00" {
		t.Fatalf("quota not persisted in session.json: left=%+v quotaAt=%q", got, saved.QuotaAt)
	}
}

func TestSessionReceiptContextWindowAndSubtaskLinks(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"

	parentDir := p.Task("parent-audit")
	childDir := p.Task("audit-batch-1")
	for _, d := range []string{parentDir, childDir} {
		if err := os.MkdirAll(filepath.Join(d, ".run"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	childMeta := workspace.Meta{
		Parent:       "parent-audit",
		Engine:       "agy",
		Model:        "gemini-4-hydrogen",
		ActiveModel:  "gemini-4-hydrogen",
		Effort:       "medium",
		ActiveEffort: "medium",
		Usage:        json.RawMessage(`{"input_tokens":120000,"cache_read_tokens":2500000,"output_tokens":18000}`),
	}
	if err := workspace.WriteMeta(childDir, childMeta); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childDir, "receipt.md"), []byte(workspace.Receipt("closed", "zh", "批次 1 完成。")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.RecordSubtask(parentDir, "audit-batch-1"); err != nil {
		t.Fatal(err)
	}

	// Without known window capacity (e.g. agy): show dedicated context window line without noisy round/steps or warning banners.
	agyNormalMeta := workspace.Meta{
		Engine:        "agy",
		Model:         "gemini-4-neon",
		Effort:        "xhigh",
		Round:         4,
		Steps:         32,
		ContextTokens: 96000,
	}
	agyNormalDoc := sessionReceipt(workspace.Receipt("review", "zh", "已完成。"), parentDir, cfg, agyNormalMeta)
	if !strings.Contains(agyNormalDoc, "- 上下文窗口：96K\n") || strings.Contains(agyNormalDoc, "command: compact") {
		t.Fatalf("unexpected normal agy context window line:\n%s", agyNormalDoc)
	}

	agyMeta := workspace.Meta{
		Engine:        "agy",
		Model:         "gemini-4-neon",
		Effort:        "xhigh",
		Round:         11,
		Steps:         271,
		ContextTokens: 452000,
		Usage:         json.RawMessage(`{"input_tokens":658000,"cache_read_tokens":20000000,"output_tokens":142000,"thinking_tokens":61000,"total_tokens":800000}`),
	}
	agyDoc := sessionReceipt(workspace.Receipt("review", "zh", "已完成。"), parentDir, cfg, agyMeta)
	if strings.Contains(agyDoc, "长会话提醒") || strings.Contains(agyDoc, "⚠️") {
		t.Fatalf("unexpected nagging warning in receipt:\n%s", agyDoc)
	}
	if !strings.Contains(agyDoc, "- 上下文窗口：452K（上下文较长，建议顶部填 command: compact 压缩，或新开任务承接）\n") || strings.Contains(agyDoc, "第 11 轮") || strings.Contains(agyDoc, "271 步") {
		t.Fatalf("unexpected context window line:\n%s", agyDoc)
	}
	wantZHSubtasks := "- 子任务（1）：\n  1. [audit-batch-1](/.inbox/tasks/audit-batch-1/receipt.md) (`closed` · `gemini-4-hydrogen/medium`)\n- 子任务汇总：input 120K · cache 2.5M · output 18K\n"
	if !strings.Contains(agyDoc, wantZHSubtasks) {
		t.Fatalf("unexpected zh subtask ordered list in receipt:\nwant substring:\n%s\ngot:\n%s", wantZHSubtasks, agyDoc)
	}

	// With known window capacity (e.g. codex): show used / window (pct%) cleanly in both zh and en.
	codexMeta := workspace.Meta{
		Engine:        "codex",
		Model:         "gpt-6.2-terra",
		Effort:        "high",
		Round:         3,
		ContextTokens: 114000,
		ContextWindow: 258400,
		Usage:         json.RawMessage(`{"input_tokens":114000,"output_tokens":1200}`),
	}
	codexDocZH := sessionReceipt(workspace.Receipt("needs-you", "zh", "待确认。"), parentDir, cfg, codexMeta)
	if !strings.Contains(codexDocZH, "- 上下文窗口：114K / 258K (44%)\n") || strings.Contains(codexDocZH, "第 3 轮") {
		t.Fatalf("unexpected codex zh context window line:\n%s", codexDocZH)
	}
	cfg.Language = "en"
	codexDocEN := sessionReceipt(workspace.Receipt("needs-you", "en", "Confirm."), parentDir, cfg, codexMeta)
	if !strings.Contains(codexDocEN, "- Context window: 114K / 258K (44%)\n") || strings.Contains(codexDocEN, "round 3") {
		t.Fatalf("unexpected codex en context window line:\n%s", codexDocEN)
	}
	wantENSubtasks := "- Subtasks (1):\n  1. [audit-batch-1](/.inbox/tasks/audit-batch-1/receipt.md) (`closed` · `gemini-4-hydrogen/medium`)\n- Subtasks total: input 120K · cache 2.5M · output 18K\n"
	if !strings.Contains(codexDocEN, wantENSubtasks) {
		t.Fatalf("unexpected en subtask ordered list in receipt:\nwant substring:\n%s\ngot:\n%s", wantENSubtasks, codexDocEN)
	}
}

func TestFormatSubtasksSectionOrderedListMultipleItems(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	parentDir := p.Task("parent-multi")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}

	child1 := p.Task("mr1-readonly-review")
	child2 := p.Task("mr2-readonly-review")
	for _, d := range []string{child1, child2} {
		if err := os.MkdirAll(filepath.Join(d, ".run"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := workspace.WriteMeta(child1, workspace.Meta{
		Parent:       "parent-multi",
		ActiveModel:  "model-light",
		ActiveEffort: "medium",
		Usage:        json.RawMessage(`{"input_tokens":120000,"cache_read_tokens":1200000,"output_tokens":12000}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child1, "receipt.md"), []byte(workspace.Receipt("closed", "zh", "ok")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(child2, workspace.Meta{
		Parent: "parent-multi",
		Model:  "model-`alt`\n",
		Usage:  json.RawMessage(`{"input_tokens":80000,"output_tokens":6000}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child2, "receipt.md"), []byte(workspace.Receipt("running", "zh", "working")), 0644); err != nil {
		t.Fatal(err)
	}
	// Third subtask is still queued (no receipt.md or session.json yet).
	for _, id := range []string{"mr1-readonly-review", "mr2-readonly-review", "mr3-readonly-review"} {
		if err := workspace.RecordSubtask(parentDir, id); err != nil {
			t.Fatal(err)
		}
	}

	wantZH := strings.Join([]string{
		"- 子任务（3）：",
		"  1. [mr3-readonly-review](/.inbox/tasks/mr3-readonly-review/receipt.md) (`queued`)",
		"  2. [mr2-readonly-review](/.inbox/tasks/mr2-readonly-review/receipt.md) (`running` · `model-alt`)",
		"  3. [mr1-readonly-review](/.inbox/tasks/mr1-readonly-review/receipt.md) (`closed` · `model-light/medium`)",
		"- 子任务汇总：input 200K · cache 1.2M · output 18K",
		"",
	}, "\n")
	if got := formatSubtasksSection(parentDir, "zh"); got != wantZH {
		t.Fatalf("formatSubtasksSection(zh) mismatch:\n--- want ---\n%s\n--- got ---\n%s", wantZH, got)
	}

	wantEN := strings.Join([]string{
		"- Subtasks (3):",
		"  1. [mr3-readonly-review](/.inbox/tasks/mr3-readonly-review/receipt.md) (`queued`)",
		"  2. [mr2-readonly-review](/.inbox/tasks/mr2-readonly-review/receipt.md) (`running` · `model-alt`)",
		"  3. [mr1-readonly-review](/.inbox/tasks/mr1-readonly-review/receipt.md) (`closed` · `model-light/medium`)",
		"- Subtasks total: input 200K · cache 1.2M · output 18K",
		"",
	}, "\n")
	if got := formatSubtasksSection(parentDir, "en"); got != wantEN {
		t.Fatalf("formatSubtasksSection(en) mismatch:\n--- want ---\n%s\n--- got ---\n%s", wantEN, got)
	}
}

func TestFormatSubtasksSectionFoldsBeyondSixNewestFirst(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	parentDir := p.Task("parent-many")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 8; i++ {
		id := fmt.Sprintf("sub-%d", i)
		childDir := p.Task(id)
		if err := os.MkdirAll(filepath.Join(childDir, ".run"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := workspace.WriteMeta(childDir, workspace.Meta{
			Parent: "parent-many",
			Usage:  json.RawMessage(`{"input_tokens":1000,"output_tokens":500}`),
		}); err != nil {
			t.Fatal(err)
		}
		if err := workspace.RecordSubtask(parentDir, id); err != nil {
			t.Fatal(err)
		}
	}

	gotZH := formatSubtasksSection(parentDir, "zh")
	wantZH := strings.Join([]string{
		"- 子任务（8）：",
		"  1. [sub-8](/.inbox/tasks/sub-8/receipt.md) (`queued`)",
		"  2. [sub-7](/.inbox/tasks/sub-7/receipt.md) (`queued`)",
		"  3. [sub-6](/.inbox/tasks/sub-6/receipt.md) (`queued`)",
		"  4. [sub-5](/.inbox/tasks/sub-5/receipt.md) (`queued`)",
		"  5. [sub-4](/.inbox/tasks/sub-4/receipt.md) (`queued`)",
		"  6. [sub-3](/.inbox/tasks/sub-3/receipt.md) (`queued`)",
		"",
		"  <details>",
		"  <summary>更早子任务（2）</summary>",
		"",
		"  7. [sub-2](/.inbox/tasks/sub-2/receipt.md) (`queued`)",
		"  8. [sub-1](/.inbox/tasks/sub-1/receipt.md) (`queued`)",
		"",
		"  </details>",
		"- 子任务汇总：input 8.0K · output 4.0K",
		"",
	}, "\n")
	if gotZH != wantZH {
		t.Fatalf("formatSubtasksSection(zh) mismatch:\n--- want ---\n%s\n--- got ---\n%s", wantZH, gotZH)
	}

	gotEN := formatSubtasksSection(parentDir, "en")
	if !strings.Contains(gotEN, "  <summary>Earlier subtasks (2)</summary>") {
		t.Fatalf("expected English earlier subtasks fold summary:\n%s", gotEN)
	}
}

func TestReadRoundCodexMetricsCapturesContextWindow(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	line := `{"timestamp":"2026-12-02T03:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":114013,"cached_input_tokens":32256}},"rate_limits":{"primary":{"used_percent":12,"window_minutes":300}}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "rollout-sess-cw.jsonl"), []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := readRoundCodexMetrics(home, workspace.Meta{SessionID: "sess-cw", Started: "2026-12-02T03:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if m.ContextWindow != 258400 || m.ContextTokens != 114013 || !strings.Contains(string(m.Quota), `"used_percent":12`) {
		t.Fatalf("unexpected codex metrics: %+v", m)
	}
}

func TestPublishReadyReceiptIncludesCodexMetricsOnSingleWrite(t *testing.T) {
	codexHome := t.TempDir()
	sessionsDir := filepath.Join(codexHome, "sessions")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatal(err)
	}
	rolloutPath := filepath.Join(sessionsDir, "rollout-sess-codex-early.jsonl")
	initialLine := `{"timestamp":"2026-12-02T03:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":114013,"cached_input_tokens":32256}},"rate_limits":{"primary":{"used_percent":25,"window_minutes":300}}}}` + "\n"
	if err := os.WriteFile(rolloutPath, []byte(initialLine), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexHome)

	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.Notifications = false
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	taskDir := p.Task("codex-early-handoff")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{
		Engine:      "codex",
		Model:       "gpt-6.2-terra",
		ActiveModel: "gpt-6.2-terra",
		Effort:      "high",
		Round:       2,
		Started:     "2026-12-02T03:00:00Z",
		SessionID:   "sess-codex-early",
		PID:         99999,
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	if err := workspace.AtomicWrite(receiptPath, []byte(workspace.Receipt("running", "zh", "正在执行。")), 0644); err != nil {
		t.Fatal(err)
	}
	draftPath := filepath.Join(taskDir, ".run", "next-receipt.md")
	draftDoc := "---\nstatus: review\n---\n## 结论\n\n已完成。\n\n## 你的答复\n"
	if err := os.WriteFile(draftPath, []byte(draftDoc), 0600); err != nil {
		t.Fatal(err)
	}
	oldDraftTime := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(draftPath, oldDraftTime, oldDraftTime); err != nil {
		t.Fatal(err)
	}

	svc := &Service{paths: p, active: map[string]*process{}}
	state := &eventState{
		session: "sess-codex-early",
		usage:   json.RawMessage(`{"input_tokens":114013,"output_tokens":1200}`),
	}
	job := &process{state: state}
	svc.active["codex-early-handoff"] = job

	task := workspace.Task{ID: "codex-early-handoff", Path: taskDir, Status: "running", Meta: meta}
	if err := svc.publishReadyReceipt(cfg, task); err != nil {
		t.Fatalf("publishReadyReceipt: %v", err)
	}

	publishedRaw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	published := string(publishedRaw)
	if !strings.Contains(published, "- 额度：5h 剩 75%") {
		t.Fatalf("early codex handoff receipt missing quota:\n%s", published)
	}
	if !strings.Contains(published, "- 上下文窗口：114K / 258K (44%)\n") {
		t.Fatalf("early codex handoff receipt missing context window:\n%s", published)
	}
	if strings.Contains(published, "session.svg") {
		t.Fatalf("plain-text receipt should not reference session.svg:\n%s", published)
	}

	// Freeze receipt mtime, append a later rollout token_count, and finish:
	// receipt.md must stay untouched while session.json records final metrics.
	stamp := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(receiptPath, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	finalLine := `{"timestamp":"2026-12-02T03:00:09Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":118000,"cached_input_tokens":34000}},"rate_limits":{"primary":{"used_percent":26,"window_minutes":300}}}}` + "\n"
	if err := os.WriteFile(rolloutPath, []byte(initialLine+finalLine), 0600); err != nil {
		t.Fatal(err)
	}
	state.completed = true
	svc.finish(context.Background(), cfg, taskDir, "codex", state, nil, job)

	afterRaw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterRaw) != published {
		t.Fatalf("receipt.md rewritten after codex early handoff:\n%s", afterRaw)
	}
	afterInfo, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(stamp) {
		t.Fatalf("receipt.md ModTime changed after finish: got %v, want %v", afterInfo.ModTime(), stamp)
	}
	saved, err := workspace.ReadMeta(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ContextWindow != 258400 || saved.ContextTokens != 118000 || !strings.Contains(quotaText(saved.Quota, "zh"), "5h 剩 74%") {
		t.Fatalf("final codex metrics not persisted in session.json: ctx=%d/%d quota=%s", saved.ContextTokens, saved.ContextWindow, string(saved.Quota))
	}
}

func TestPreToolUseHookBlocksNativeSubagentsOnlyInsideInbox(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "gemini-4-neon", ReasoningEffort: "xhigh"}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	// 1. Outside Inbox (INBOX_TASK_DIR unset): always allow.
	t.Setenv("INBOX_TASK_DIR", "")
	var out bytes.Buffer
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"invoke_subagent"}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"allow"`) {
		t.Fatalf("non-inbox session should allow invoke_subagent, got %s", out.String())
	}

	// 2. Inside Inbox: deny invoke_subagent, define_subagent, run_workflow, swarm; allow run_command.
	t.Setenv("INBOX_WORKSPACE", p.Root)
	t.Setenv("INBOX_TASK_DIR", p.Task("demo-parent"))
	t.Setenv("INBOX_LANGUAGE", "zh")
	for _, blocked := range []string{"invoke_subagent", "define_subagent", "run_workflow", "swarm"} {
		out.Reset()
		if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"`+blocked+`"}}`), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"decision":"deny"`) || !strings.Contains(out.String(), "subtask") {
			t.Fatalf("expected deny with subtask guidance for %s, got %s", blocked, out.String())
		}
	}
	out.Reset()
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"run_command"}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"allow"`) {
		t.Fatalf("expected run_command to be allowed, got %s", out.String())
	}

	// 2b. Default allowlist allows capability-only invoke_subagent(TypeName=image-generator)
	// while still denying general-purpose subagents (research/self).
	out.Reset()
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"invoke_subagent","args":{"TypeName":"image-generator","Role":"Asset Artist","Prompt":"studio photo"}}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"allow"`) {
		t.Fatalf("expected default allowlist to permit image-generator, got %s", out.String())
	}
	out.Reset()
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"invoke_subagent","args":{"TypeName":"research","Role":"Researcher","Prompt":"scan"}}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"deny"`) {
		t.Fatalf("expected research subagent to remain denied, got %s", out.String())
	}
	if proto := staticInboxProtocol(p, cfg); !strings.Contains(proto, "`image-generator`") {
		t.Fatalf("expected staticInboxProtocol to document allowlisted image-generator, got %s", proto)
	}

	// 2c. Explicit subtask.allow_native_types overrides the default allowlist.
	cfg.Subtask.AllowNativeTypes = []string{"custom-media"}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"invoke_subagent","args":{"TypeName":"custom-media"}}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"allow"`) {
		t.Fatalf("expected custom-media to be allowed, got %s", out.String())
	}
	out.Reset()
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"invoke_subagent","args":{"TypeName":"image-generator"}}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"deny"`) {
		t.Fatalf("expected image-generator to be denied when excluded from explicit allow_native_types, got %s", out.String())
	}
	cfg.Subtask.AllowNativeTypes = []string{}
	if proto := staticInboxProtocol(p, cfg); strings.Contains(proto, "except allowlisted") {
		t.Fatalf("expected empty allow_native_types to omit exception clause, got %s", proto)
	}
	cfg.Subtask.AllowNativeTypes = nil

	// 3. Opt-out via subtask.block_native=false allows invoke_subagent.
	off := false
	cfg.Subtask.BlockNative = &off
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := HandleHook(p, "pre-tool-use", strings.NewReader(`{"toolCall":{"name":"invoke_subagent"}}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"allow"`) {
		t.Fatalf("expected block_native=false to allow invoke_subagent, got %s", out.String())
	}
}

func TestSubtaskDefaultsConcurrencyArchiveAndDreamingExclusion(t *testing.T) {
	root := t.TempDir()
	projDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}

	// Build a fast fake agy binary that records max observed concurrency and model/effort args,
	// then writes a valid handoff receipt.
	fakeSrc := filepath.Join(root, "fake-agy.go")
	const src = `package main
import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)
func main() {
	dir := os.Getenv("INBOX_TASK_DIR")
	trackDir := os.Getenv("CONCURRENCY_DIR")
	var model, effort string
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "--model" && i+1 < len(os.Args) { model = os.Args[i+1] }
		if os.Args[i] == "--effort" && i+1 < len(os.Args) { effort = os.Args[i+1] }
	}
	_ = os.WriteFile(filepath.Join(dir, ".run", "seen-args.txt"), []byte(model+"|"+effort), 0600)
	lockFile := filepath.Join(trackDir, filepath.Base(dir)+".active")
	_ = os.WriteFile(lockFile, []byte("1"), 0600)
	// Sample active count during brief execution window.
	entries, _ := os.ReadDir(trackDir)
	active := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".active") { active++ }
	}
	_ = os.WriteFile(filepath.Join(trackDir, filepath.Base(dir)+".count"), []byte(strconv.Itoa(active)), 0600)
	time.Sleep(180 * time.Millisecond)
	_ = os.Remove(lockFile)
	handoff := os.Getenv("INBOX_HANDOFF_PATH")
	_ = os.WriteFile(handoff, []byte("---\nstatus: review\n---\n## 结论\n\nSubtask finished.\n\n## 你的答复\n"), 0600)
	fmt.Println("{\"event\":\"init\",\"conversation_id\":\"sub-conv-" + filepath.Base(dir) + "\"}")
	fmt.Println("{\"event\":\"step_update\",\"step_update\":{\"step_index\":1,\"state\":\"DONE\",\"step_type\":\"agent_response\",\"usage\":{\"input_tokens\":1000,\"cache_read_tokens\":2000,\"output_tokens\":200,\"total_tokens\":1200}}}")
	fmt.Println("{\"event\":\"result\",\"conversation_id\":\"sub-conv-" + filepath.Base(dir) + "\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"done\",\"usage\":{\"input_tokens\":1000,\"cache_read_tokens\":2000,\"output_tokens\":200,\"total_tokens\":1200}}}")
}
`
	if err := os.WriteFile(fakeSrc, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(root, "fake-agy")
	if runtime.GOOS == "windows" {
		fakeBin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", fakeBin, fakeSrc).CombinedOutput(); err != nil {
		t.Fatalf("build fake agy: %v %s", err, out)
	}

	trackDir := filepath.Join(root, "concurrency")
	if err := os.MkdirAll(trackDir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONCURRENCY_DIR", trackDir)

	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.Unattended = true
	cfg.Notifications = false
	cfg.DefaultExecutor = "agy"
	cfg.Projects = map[string]string{"demo": projDir}
	cfg.Engines["agy"] = settings.Engine{Command: fakeBin, Model: "gemini-4-neon", ReasoningEffort: "xhigh"}
	cfg.Subtask = settings.SubtaskConfig{
		Engine:        "agy",
		Model:         "gemini-4-hydrogen",
		Effort:        "medium",
		MaxConcurrent: 2,
	}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	// Create parent task.
	parentDir := p.Task("parent-1")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "request.md"), []byte("Parent task request.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(parentDir, workspace.Meta{Project: "demo", Engine: "agy", Model: "gemini-4-neon", Effort: "xhigh"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "receipt.md"), []byte(workspace.Receipt("needs-you", "zh", "父任务等待中。")), 0644); err != nil {
		t.Fatal(err)
	}

	// Queue 4 subtasks: 3 using subtask defaults, 1 explicitly overriding model/effort.
	for i := 1; i <= 4; i++ {
		id := "sub-" + string(rune('0'+i))
		fields := map[string]string{"id": id, "parent": "parent-1"}
		if i == 4 {
			fields["model"] = "gemini-4-neon"
			fields["effort"] = "low"
		}
		doc := workspace.Document(fields, "Run shard "+id+"\n")
		if err := os.WriteFile(filepath.Join(p.Queue(), id+".md"), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
	}

	if err := Run(context.Background(), p, true); err != nil {
		t.Fatalf("Run(once): %v", err)
	}

	// Verify concurrency never exceeded 2 and defaults/overrides took effect.
	for i := 1; i <= 4; i++ {
		id := "sub-" + string(rune('0'+i))
		cntRaw, err := os.ReadFile(filepath.Join(trackDir, id+".count"))
		if err != nil {
			t.Fatalf("missing concurrency sample for %s: %v", id, err)
		}
		if strings.TrimSpace(string(cntRaw)) > "2" {
			t.Fatalf("subtask %s saw active concurrency %s > limit 2", id, string(cntRaw))
		}
		argsRaw, err := os.ReadFile(filepath.Join(p.Task(id), ".run", "seen-args.txt"))
		if err != nil {
			t.Fatalf("missing seen-args for %s: %v", id, err)
		}
		wantArgs := "gemini-4-hydrogen|medium"
		if i == 4 {
			wantArgs = "gemini-4-neon|low"
		}
		if string(argsRaw) != wantArgs {
			t.Fatalf("%s launched with %q, want %q", id, string(argsRaw), wantArgs)
		}
		meta, err := workspace.ReadMeta(p.Task(id))
		if err != nil || meta.Parent != "parent-1" || meta.Project != "demo" || meta.ContextTokens != 3000 {
			t.Fatalf("unexpected meta for %s: %+v err=%v", id, meta, err)
		}
		recRaw, err := os.ReadFile(filepath.Join(p.Task(id), "receipt.md"))
		if err != nil || workspace.Status(string(recRaw)) != "closed" {
			t.Fatalf("expected subtask %s to auto-archive to closed, got %q (err=%v)", id, workspace.Status(string(recRaw)), err)
		}
	}

	// Verify auto-archived subtasks stay out of action/, done/, project archive, and Dreaming collect.
	if err := workspace.SyncViews(p, cfg.ViewStyle); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"action", "done"} {
		entries, _ := filepath.Glob(filepath.Join(p.Root, dir, "*sub-*"))
		if len(entries) > 0 {
			t.Fatalf("auto-archived subtask leaked into %s/: %v", dir, entries)
		}
	}
	if _, err := os.Stat(p.ProjectArchive("demo")); !os.IsNotExist(err) {
		// Ensure no symlink inside archive points to any subtask.
		entries, _ := filepath.Glob(filepath.Join(p.ProjectArchive("demo"), "*", "*sub-*"))
		if len(entries) > 0 {
			t.Fatalf("closed subtask leaked into project archive: %v", entries)
		}
	}
	projs, err := workspace.ListProjects(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range projs {
		if pr.Name == "demo" && pr.ArchivedCount != 0 {
			t.Fatalf("closed subtask should not increment project ArchivedCount, got %d", pr.ArchivedCount)
		}
	}
	batch, err := dreaming.Collect(p, cfg, dreaming.DefaultOptions(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, bundles := range batch.ByProject {
		for _, cand := range bundles {
			if strings.HasPrefix(cand.ID, "sub-") {
				t.Fatalf("subtask %s leaked into dreaming.Collect ByProject", cand.ID)
			}
		}
	}
	for _, skip := range batch.AutoSkip {
		if strings.HasPrefix(skip.ID, "sub-") {
			t.Fatalf("subtask %s leaked into dreaming.Collect AutoSkip", skip.ID)
		}
	}
}

func TestSyncTaskModelResetClearsStaleSessionMetrics(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.QuietSeconds = 0
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "codex-default", ReasoningEffort: "high"}
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "agy-default", ReasoningEffort: "medium"}
	taskDir := p.Task("switch-reset")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{
		Engine:        "codex",
		Model:         "codex-default",
		ActiveModel:   "codex-default",
		Effort:        "high",
		ActiveEffort:  "high",
		ReceiptEngine: "codex",
		ReceiptModel:  "codex-default",
		ReceiptEffort: "high",
		SessionID:     "codex-sess-1",
		ContextTokens: 114000,
		ContextWindow: 258400,
		Steps:         12,
		Quota:         json.RawMessage(`{"primary":{"used_percent":20,"window_minutes":300}}`),
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receipt := "---\nstatus: needs-you\nengine: agy\nmodel: agy-default\neffort: medium\n---\n## Conclusion\n\nDone.\n\n## Your reply\n"
	if err := os.WriteFile(filepath.Join(taskDir, "receipt.md"), []byte(receipt), 0644); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: p, active: map[string]*process{}}
	task := workspace.Task{ID: "switch-reset", Path: taskDir, Status: "needs-you", Meta: meta}
	if _, err := svc.syncTaskModel(cfg, task, taskDir, &meta, receipt, nil); err != nil {
		t.Fatalf("syncTaskModel: %v", err)
	}
	if meta.SessionID != "" || meta.ContextTokens != 0 || meta.ContextWindow != 0 || meta.Steps != 0 || len(meta.Quota) != 0 {
		t.Fatalf("stale session metrics survived engine switch: %+v", meta)
	}
}

func TestTaskBindingBlockIncludesParentWithoutProcessEnv(t *testing.T) {
	t.Setenv("INBOX_PARENT_TASK_ID", "")
	block := taskBindingBlock("/tmp/ws", "/tmp/ws/.inbox/tasks/child-1", "goal-a", "parent-9", "en")
	if !strings.Contains(block, "PARENT=parent-9\n") || !strings.Contains(block, "GOAL=goal-a") {
		t.Fatalf("taskBindingBlock missing explicit PARENT or GOAL:\n%s", block)
	}
}

func TestDirectFrontmatterCloseHaltsNestedSubtasks(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	cfg.Notifications = false
	cfg.Projects = map[string]string{"demo": t.TempDir()}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	makeTask := func(id, status, parent string) string {
		dir := p.Task(id)
		if err := os.MkdirAll(filepath.Join(dir, ".run"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "request.md"), []byte("task "+id+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := workspace.WriteMeta(dir, workspace.Meta{Project: "demo", Parent: parent, Queued: status == "running"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "receipt.md"), []byte(workspace.Receipt(status, "en", "body")), 0644); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	parentDir := makeTask("parent-fm", "closed", "")
	childDir := makeTask("child-fm", "running", "parent-fm")
	grandDir := makeTask("grand-fm", "running", "child-fm")
	if err := workspace.RecordSubtask(parentDir, "child-fm"); err != nil {
		t.Fatal(err)
	}
	if err := workspace.RecordSubtask(childDir, "grand-fm"); err != nil {
		t.Fatal(err)
	}

	svc := &Service{paths: p, active: map[string]*process{}}
	parentMeta, _ := workspace.ReadMeta(parentDir)
	if err := svc.task(context.Background(), cfg, workspace.Task{ID: "parent-fm", Path: parentDir, Status: "closed", Meta: parentMeta}); err != nil {
		t.Fatalf("parent task tick: %v", err)
	}
	for _, dir := range []string{childDir, grandDir} {
		raw, err := os.ReadFile(filepath.Join(dir, "receipt.md"))
		if err != nil {
			t.Fatal(err)
		}
		if got := workspace.Status(string(raw)); got != "closed" {
			t.Fatalf("expected nested subtask %s closed after direct parent close, got %q", filepath.Base(dir), got)
		}
	}
}
