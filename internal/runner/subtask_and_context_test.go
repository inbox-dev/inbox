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

	agyexec "github.com/inbox-dev/inbox/internal/executor/agy"
	"github.com/inbox-dev/inbox/internal/executor"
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
	// Final result usage overrides totals while keeping latest ContextTokens.
	resLine := `{"event":"result","conversation_id":"conv-step-1","result":{"status":"SUCCESS","response":"ok","usage":{"input_tokens":13050,"cache_read_tokens":190000,"output_tokens":1020,"thinking_tokens":360,"total_tokens":14070}}}`
	if err := e.ParseStreamLine([]byte(resLine), &st); err != nil {
		t.Fatal(err)
	}
	if st.ContextTokens != 188000 {
		t.Fatalf("ContextTokens overwritten after result: %d", st.ContextTokens)
	}
	if !strings.Contains(string(st.Usage), `"total_tokens":14070`) {
		t.Fatalf("expected result usage to take precedence, got %s", st.Usage)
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

	// Without known window capacity (e.g. agy): show dedicated context window line + round + steps, no warning callout.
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
	if !strings.Contains(agyDoc, "- 上下文窗口：452K · 第 11 轮 · 271 步\n") {
		t.Fatalf("missing dedicated context window metric line:\n%s", agyDoc)
	}
	if !strings.Contains(agyDoc, "[audit-batch-1](/.inbox/tasks/audit-batch-1/receipt.md)") || !strings.Contains(agyDoc, "子任务汇总") {
		t.Fatalf("missing subtask links or rollup in receipt:\n%s", agyDoc)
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
	if !strings.Contains(codexDocZH, "- 上下文窗口：114K / 258K (44%) · 第 3 轮\n") {
		t.Fatalf("unexpected codex zh context window line:\n%s", codexDocZH)
	}
	cfg.Language = "en"
	codexDocEN := sessionReceipt(workspace.Receipt("needs-you", "en", "Confirm."), parentDir, cfg, codexMeta)
	if !strings.Contains(codexDocEN, "- Context window: 114K / 258K (44%) · round 3\n") {
		t.Fatalf("unexpected codex en context window line:\n%s", codexDocEN)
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

	// 2. Inside Inbox: deny invoke_subagent, define_subagent, run_workflow; allow run_command.
	t.Setenv("INBOX_WORKSPACE", p.Root)
	t.Setenv("INBOX_TASK_DIR", p.Task("demo-parent"))
	t.Setenv("INBOX_LANGUAGE", "zh")
	for _, blocked := range []string{"invoke_subagent", "define_subagent", "run_workflow"} {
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
	cfg.DefaultProject = "demo"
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
	}

	// Close one subtask and verify it is excluded from project archive symlinks and Dreaming collect.
	if err := workspace.QueueReply(p.Task("sub-1"), "close"); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SyncViews(p, cfg.ViewStyle); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.ProjectArchive("demo")); !os.IsNotExist(err) {
		// Ensure no symlink inside archive points to sub-1.
		entries, _ := filepath.Glob(filepath.Join(p.ProjectArchive("demo"), "*", "*sub-1*"))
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
