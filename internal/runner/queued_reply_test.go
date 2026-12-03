package runner

import (
	"context"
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

const queuedFakeSource = `package main
import("fmt";"io";"os";"path/filepath";"strings";"time")
func main(){
 time.AfterFunc(15*time.Second, func(){ os.Exit(2) })
 args := os.Args[1:]
 b, _ := io.ReadAll(os.Stdin)
 prompt := string(b)
 path := os.Getenv("INBOX_TASK_DIR")
 if path == "" { os.Exit(3) }
 resume := false
 for _, a := range args { if a == "resume" { resume = true } }
 fmt.Println("{\"type\":\"thread.started\",\"thread_id\":\"queued-thread-1\"}")
 fmt.Println("{\"type\":\"turn.started\"}")
 if !resume {
  fmt.Println("{\"type\":\"item.completed\",\"item\":{\"type\":\"file_change\",\"changes\":[{\"path\":\"internal/runner/demo.go\",\"kind\":\"modify\"}]}}")
  fmt.Println("{\"type\":\"item.started\",\"item\":{\"id\":\"cmd-1\",\"type\":\"command_execution\",\"command\":\"go test ./internal/runner/...\"}}")
  _ = os.WriteFile(filepath.Join(path, ".run", "round1.started"), []byte("1"), 0600)
  gate := filepath.Join(path, ".run", "release.gate")
  for {
   if _, err := os.Stat(gate); err == nil { break }
   time.Sleep(30 * time.Millisecond)
  }
  if strings.Contains(prompt, "FAIL_AFTER_GATE") {
   fmt.Println("{\"type\":\"turn.failed\",\"error\":{\"message\":\"simulated build failure\"}}")
   os.Exit(1)
  }
  _ = os.WriteFile(filepath.Join(path, ".run", "next-receipt.md"), []byte("---\nstatus: review\n---\n## Conclusion\nround 1 done\n\n## Your reply\n"), 0600)
  fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}")
  return
 }
 _ = os.WriteFile(filepath.Join(path, ".run", "round2-prompt.txt"), []byte(prompt), 0600)
 _ = os.WriteFile(filepath.Join(path, ".run", "next-receipt.md"), []byte("---\nstatus: review\n---\n## Conclusion\nround 2 done\n\n## Your reply\n"), 0600)
 fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":12,\"output_tokens\":6}}")
}`

func setupQueuedFake(t *testing.T, lang string) workspace.Paths {
	t.Helper()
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
	source := filepath.Join(root, "fake_queued.go")
	if err := os.WriteFile(source, []byte(queuedFakeSource), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "fake-codex-queued")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", binary, source)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake: %v %s", err, out)
	}
	cfg := settings.Defaults()
	cfg.Language = lang
	cfg.DefaultProject = "demo"
	cfg.Projects["demo"] = project
	cfg.QuietSeconds = 1
	cfg.Unattended = true
	cfg.Notifications = false
	engine := cfg.Engines["codex"]
	engine.Command = binary
	cfg.Engines["codex"] = engine
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	return p
}

func ageFile(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestParseQueuedReplyCommands(t *testing.T) {
	cases := []struct {
		in      string
		wantCmd replyCommand
		wantPay string
	}{
		{"next: add tests", cmdQueue, "add tests"},
		{"NEXT:   add tests\nline 2", cmdQueue, "add tests\nline 2"},
		{"queue：follow up", cmdQueue, "follow up"},
		{"排队：顺便补单测", cmdQueue, "顺便补单测"},
		{"下轮: 检查边界条件", cmdQueue, "检查边界条件"},
		{"next:   ", cmdQueue, ""},
		{"next week we should refactor", cmdNone, ""},
		{"排队逻辑有问题", cmdNone, ""},
		{"stop", cmdStop, ""},
	}
	for _, tc := range cases {
		if got := parseReplyCommand(tc.in); got != tc.wantCmd {
			t.Errorf("parseReplyCommand(%q) = %q, want %q", tc.in, got, tc.wantCmd)
		}
		if tc.wantCmd == cmdQueue {
			gotPay, ok := extractQueuedReply(tc.in)
			if !ok || gotPay != tc.wantPay {
				t.Errorf("extractQueuedReply(%q) = (%q, %v), want (%q, true)", tc.in, gotPay, ok, tc.wantPay)
			}
		}
	}
}

func TestSummarizeObjectiveAndRenderRunningConclusion(t *testing.T) {
	objReq := summarizeObjective([]byte("---\nproject: inbox\n---\n# Fix parser\nwith token=sk-secret1234567890"), "")
	if !strings.Contains(objReq, "Fix parser") || strings.Contains(objReq, "sk-secret1234567890") {
		t.Fatalf("unexpected summarized request objective: %q", objReq)
	}
	objAns := summarizeObjective([]byte("---\nproject: inbox\n---\noriginal"), "follow up on edge cases")
	if objAns != "follow up on edge cases" {
		t.Fatalf("expected answer to override request objective, got %q", objAns)
	}

	renderedZH := renderRunningConclusion("zh", "正在执行。", objAns, []string{"顺便补 Windows 测试"})
	for _, want := range []string{"本轮目标：follow up on edge cases", "### 已排队（本轮结束后自动继续）", "1. 顺便补 Windows 测试"} {
		if !strings.Contains(renderedZH, want) {
			t.Errorf("zh conclusion missing %q:\n%s", want, renderedZH)
		}
	}
	renderedEN := renderRunningConclusion("en", "Running.", objAns, []string{"add windows test"})
	for _, want := range []string{"Current round: follow up on edge cases", "### Queued (runs after this round)", "1. add windows test"} {
		if !strings.Contains(renderedEN, want) {
			t.Errorf("en conclusion missing %q:\n%s", want, renderedEN)
		}
	}
}

func TestRunningReceiptWritePreservesDraftAndPostHandoff(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	taskDir := p.Task("draft-guard")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{Engine: "codex", Model: "m", Round: 1, RoundObjective: "Check draft guard", LastAnswer: "next: item 1"}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	initial := workspace.Receipt("running", "en", "Running.")
	if err := workspace.AtomicWrite(receiptPath, []byte(initial+"my concurrent unsent text\n"), 0644); err != nil {
		t.Fatal(err)
	}
	svc := instance(p)
	if err := svc.writeRunningReceiptConclusion(taskDir, cfg, meta, "Updated queued list"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(receiptPath)
	if !strings.Contains(string(after), "my concurrent unsent text") || !strings.Contains(string(after), "Updated queued list") {
		t.Fatalf("expected concurrent user text preserved alongside queued list:\n%s", after)
	}

	// Once status leaves running (post-handoff), writeRunningReceiptConclusion must be a no-op.
	finalDoc := workspace.Receipt("review", "en", "All done.")
	if err := workspace.AtomicWrite(receiptPath, []byte(finalDoc), 0644); err != nil {
		t.Fatal(err)
	}
	if err := svc.writeRunningReceiptConclusion(taskDir, cfg, meta, "stale running text"); err != nil {
		t.Fatal(err)
	}
	after, _ = os.ReadFile(receiptPath)
	if string(after) != finalDoc {
		t.Fatalf("post-handoff receipt was rewritten:\n%s", after)
	}
}

func TestQueuedReplyWhileRunningContinuesWithoutInterruptingAndZeroBackgroundRewrites(t *testing.T) {
	p := setupQueuedFake(t, "en")
	if err := os.WriteFile(filepath.Join(p.Root, "new.md"), []byte("---\nproject: demo\n---\nBuild queued flow\n"), 0600); err != nil {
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
	gatePath := filepath.Join(taskDir, ".run", "release.gate")
	t.Cleanup(func() { _ = os.WriteFile(gatePath, []byte("go"), 0600) })

	waitForCondition(t, 8*time.Second, "round 1 started and progress logged", func() bool {
		_, err := os.Stat(filepath.Join(taskDir, ".run", "round1.started"))
		if err != nil {
			return false
		}
		prog, _ := os.ReadFile(filepath.Join(taskDir, ".run", "progress.log"))
		return strings.Contains(string(prog), "internal/runner/demo.go")
	})

	// Initial running receipt shows the round objective, and subsequent ticks never rewrite receipt.md.
	beforeRaw, _ := os.ReadFile(receiptPath)
	if !strings.Contains(string(beforeRaw), "Current round: Build queued flow") {
		t.Fatalf("expected round objective in initial running receipt:\n%s", beforeRaw)
	}
	ageFile(t, receiptPath)
	beforeInfo, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := Tick(ctx, p); err != nil {
		t.Fatal(err)
	}
	afterInfo, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	afterRaw, _ := os.ReadFile(receiptPath)
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || string(afterRaw) != string(beforeRaw) {
		t.Fatalf("running receipt was unexpectedly rewritten in background during tick")
	}

	// Queue a non-interrupting reply while Round 1 is still active.
	f, err := os.OpenFile(receiptPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("next: also verify edge cases\n")
	_ = f.Close()
	ageFile(t, receiptPath)

	if err := Tick(ctx, p); err != nil {
		t.Fatal(err)
	}
	svc := instance(p)
	svc.mu.Lock()
	job := svc.active[tasks[0].ID]
	interrupted := job == nil || job.interrupted
	svc.mu.Unlock()
	if interrupted {
		t.Fatal("next: queued reply unexpectedly interrupted active round 1")
	}
	meta, err := workspace.ReadMeta(taskDir)
	if err != nil || len(meta.QueuedReplies) != 1 || meta.QueuedReplies[0] != "also verify edge cases" {
		t.Fatalf("unexpected meta.QueuedReplies: %+v err=%v", meta.QueuedReplies, err)
	}
	raw, _ := os.ReadFile(receiptPath)
	if !strings.Contains(string(raw), "1. also verify edge cases") {
		t.Fatalf("queued item missing from running receipt:\n%s", raw)
	}
	if _, ans := workspace.SplitAnswer(string(raw)); cleanAnswer(ans) != "" {
		t.Fatalf("expected reply slot to be cleared after queueing, got %q", ans)
	}

	// Release Round 1 gate: it should archive round 1 and auto-start Round 2.
	if err := os.WriteFile(gatePath, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 10*time.Second, "round 2 completed after queued continuation", func() bool {
		_ = Tick(ctx, p)
		raw, _ := os.ReadFile(receiptPath)
		return workspace.Status(string(raw)) == "review" && strings.Contains(string(raw), "round 2 done")
	})

	round1Archive, err := os.ReadFile(filepath.Join(taskDir, ".run", "rounds", "1-receipt.md"))
	if err != nil || !strings.Contains(string(round1Archive), "round 1 done") {
		t.Fatalf("round 1 archive missing or wrong: err=%v body=%s", err, round1Archive)
	}
	prevReceipt, err := os.ReadFile(filepath.Join(taskDir, ".run", "prev-receipt.md"))
	if err != nil || !strings.Contains(string(prevReceipt), "round 1 done") {
		t.Fatalf("prev-receipt.md missing archived round 1: err=%v body=%s", err, prevReceipt)
	}
	round2Prompt, err := os.ReadFile(filepath.Join(taskDir, ".run", "round2-prompt.txt"))
	if err != nil || !strings.Contains(string(round2Prompt), "also verify edge cases") {
		t.Fatalf("round 2 prompt missing queued reply: err=%v prompt=%s", err, round2Prompt)
	}
}

func TestQueuedReplyPreservedOnRoundFailure(t *testing.T) {
	p := setupQueuedFake(t, "en")
	if err := os.WriteFile(filepath.Join(p.Root, "new.md"), []byte("---\nproject: demo\n---\nFAIL_AFTER_GATE test\n"), 0600); err != nil {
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
	gatePath := filepath.Join(taskDir, ".run", "release.gate")
	t.Cleanup(func() { _ = os.WriteFile(gatePath, []byte("go"), 0600) })

	waitForCondition(t, 8*time.Second, "round 1 started", func() bool {
		_, err := os.Stat(filepath.Join(taskDir, ".run", "round1.started"))
		return err == nil
	})
	f, err := os.OpenFile(receiptPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("queue: do not auto-run after failure\n")
	_ = f.Close()
	ageFile(t, receiptPath)
	if err := Tick(ctx, p); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(gatePath, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 10*time.Second, "failed round surfaces preserved queued reply", func() bool {
		raw, _ := os.ReadFile(receiptPath)
		return workspace.Status(string(raw)) == "needs-you" && strings.Contains(string(raw), "do not auto-run after failure")
	})
	if _, err := os.Stat(filepath.Join(taskDir, ".run", "round2-prompt.txt")); err == nil {
		t.Fatal("queued reply should not auto-dispatch after a failed round")
	}
}

func TestInterruptReplyPreservesPriorQueuedReplies(t *testing.T) {
	p := setupQueuedFake(t, "en")
	if err := os.WriteFile(filepath.Join(p.Root, "new.md"), []byte("---\nproject: demo\n---\nInitial build\n"), 0600); err != nil {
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
	gatePath := filepath.Join(taskDir, ".run", "release.gate")
	t.Cleanup(func() { _ = os.WriteFile(gatePath, []byte("go"), 0600) })

	waitForCondition(t, 8*time.Second, "round 1 started", func() bool {
		_, err := os.Stat(filepath.Join(taskDir, ".run", "round1.started"))
		return err == nil
	})
	appendLine := func(s string) {
		f, err := os.OpenFile(receiptPath, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(s + "\n")
		_ = f.Close()
		ageFile(t, receiptPath)
	}
	appendLine("next: first queued requirement")
	if err := Tick(ctx, p); err != nil {
		t.Fatal(err)
	}
	appendLine("urgent override now")
	if err := Tick(ctx, p); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 10*time.Second, "interrupted continuation completed", func() bool {
		raw, _ := os.ReadFile(receiptPath)
		return workspace.Status(string(raw)) == "review" && strings.Contains(string(raw), "round 2 done")
	})
	prompt, err := os.ReadFile(filepath.Join(taskDir, ".run", "round2-prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	pText := string(prompt)
	idxFirst := strings.Index(pText, "first queued requirement")
	idxUrgent := strings.Index(pText, "urgent override now")
	if idxFirst < 0 || idxUrgent < 0 || idxFirst > idxUrgent {
		t.Fatalf("expected queued reply before urgent interrupt in prompt:\n%s", pText)
	}
}

func TestQueuedReplyOnIdleTaskDispatchesImmediately(t *testing.T) {
	p := setupQueuedFake(t, "en")
	if err := os.WriteFile(filepath.Join(p.Root, "new.md"), []byte("---\nproject: demo\n---\nIdle test\n"), 0600); err != nil {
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
	gatePath := filepath.Join(taskDir, ".run", "release.gate")
	if err := os.WriteFile(gatePath, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 8*time.Second, "round 1 completed", func() bool {
		raw, _ := os.ReadFile(receiptPath)
		return workspace.Status(string(raw)) == "review"
	})
	f, err := os.OpenFile(receiptPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("next: run immediately on idle\n")
	_ = f.Close()
	ageFile(t, receiptPath)
	if err := Tick(ctx, p); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 8*time.Second, "round 2 completed from idle next:", func() bool {
		raw, _ := os.ReadFile(receiptPath)
		return workspace.Status(string(raw)) == "review" && strings.Contains(string(raw), "round 2 done")
	})
	prompt, err := os.ReadFile(filepath.Join(taskDir, ".run", "round2-prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(prompt), "run immediately on idle") || strings.Contains(string(prompt), "next: run immediately on idle") {
		t.Fatalf("expected next: prefix stripped on idle task, got:\n%s", prompt)
	}
}
