package runner

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/lock"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const hotReloadFakeSource = `package main
import("fmt";"io";"os";"path/filepath";"time")
func main(){
	_, _ = io.ReadAll(os.Stdin)
	task := os.Getenv("INBOX_TASK_DIR")
	gate := filepath.Join(task, ".run", "release-gate")
	fmt.Println("{\"type\":\"thread.started\",\"thread_id\":\"hot-thread-1\"}")
	fmt.Println("{\"type\":\"turn.started\"}")
	fmt.Println("{\"type\":\"item.started\",\"item\":{\"type\":\"command_execution\",\"command\":\"echo phase-one\"}}")
	fmt.Println("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"[progress] phase-one-marker\"}}")
	for {
		if _, err := os.Stat(gate); err == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	fmt.Println("{\"type\":\"item.completed\",\"item\":{\"type\":\"file_change\",\"changes\":[{\"path\":\"done.go\"}]}}")
	fmt.Println("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"[progress] phase-two-marker\"}}")
	_ = os.WriteFile(filepath.Join(task, ".run", "next-receipt.md"), []byte("---\nstatus: review\n---\n## Conclusion\nhot reload completed\n\n## Your reply\n"), 0600)
	fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":5,\"output_tokens\":4}}")
}
`

func TestHotReloadWatcherHelper(t *testing.T) {
	if os.Getenv("INBOX_HOT_RELOAD_HELPER") != "1" {
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := Run(ctx, workspace.New(os.Getenv("INBOX_HOT_RELOAD_ROOT")), false); err != nil {
		t.Fatal(err)
	}
}

func startHotReloadWatcher(t *testing.T, root string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHotReloadWatcherHelper$")
	cmd.Env = append(os.Environ(), "INBOX_HOT_RELOAD_HELPER=1", "INBOX_HOT_RELOAD_ROOT="+root)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start watcher helper: %v", err)
	}
	return cmd
}

func TestHotReloadPreservesRunningExecutorAcrossConsecutiveRestarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGTERM hot handoff test requires Unix")
	}
	p, _ := setup(t)
	fakeSrc := filepath.Join(t.TempDir(), "hot-fake.go")
	fakeBin := filepath.Join(t.TempDir(), "hot-fake")
	if err := os.WriteFile(fakeSrc, []byte(hotReloadFakeSource), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", fakeBin, fakeSrc).CombinedOutput(); err != nil {
		t.Fatalf("build hot-fake: %v %s", err, out)
	}
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PollSeconds = 1
	cfg.QuietSeconds = 1
	engine := cfg.Engines["codex"]
	engine.Command = fakeBin
	cfg.Engines["codex"] = engine
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	composePath := filepath.Join(p.Root, "compose.md")
	if err := os.WriteFile(composePath, []byte("---\nproject: demo\n---\nHot reload test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(composePath, past, past)

	w1 := startHotReloadWatcher(t, p.Root)
	var task workspace.Task
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		tasks, _ := workspace.List(p)
		if len(tasks) == 1 && tasks[0].Meta.PID != 0 {
			prog, _ := os.ReadFile(filepath.Join(tasks[0].Path, ".run", "progress.log"))
			if strings.Contains(string(prog), "phase-one-marker") {
				task = tasks[0]
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if task.Path == "" {
		_ = w1.Process.Kill()
		_ = w1.Wait()
		t.Fatal("executor did not reach command_execution started before first hot reload")
	}
	origPID := task.Meta.PID
	origID := task.Meta.ProcessIdentity
	t.Cleanup(func() { stopOwnedProcess(origPID, origID) })

	// Hot reload #1: send SIGTERM to watcher #1.
	t0 := time.Now()
	if err := w1.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal w1: %v", err)
	}
	if err := w1.Wait(); err != nil {
		t.Fatalf("w1 did not exit cleanly on SIGTERM: %v", err)
	}
	if elapsed := time.Since(t0); elapsed > 3*time.Second {
		t.Fatalf("w1 took too long to detach: %v", elapsed)
	}
	if !processMatches(origPID, origID) {
		t.Fatal("executor was killed during hot reload #1")
	}
	receiptAfter1, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
	if workspace.Status(string(receiptAfter1)) != "running" {
		t.Fatalf("receipt status changed during hot reload #1: %s", receiptAfter1)
	}

	// Start watcher #2 to adopt the live executor, then perform hot reload #2.
	w2 := startHotReloadWatcher(t, p.Root)
	time.Sleep(600 * time.Millisecond)
	if !processMatches(origPID, origID) {
		_ = w2.Process.Kill()
		_ = w2.Wait()
		t.Fatal("executor died under watcher #2")
	}
	if err := w2.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal w2: %v", err)
	}
	if err := w2.Wait(); err != nil {
		t.Fatalf("w2 did not exit cleanly on second SIGTERM: %v", err)
	}
	if !processMatches(origPID, origID) {
		t.Fatal("executor was killed during consecutive hot reload #2")
	}

	// Start watcher #3, release the executor gate, and verify live progress + final receipt.
	w3 := startHotReloadWatcher(t, p.Root)
	defer func() {
		_ = w3.Process.Signal(syscall.SIGTERM)
		_ = w3.Wait()
	}()
	time.Sleep(400 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(task.Path, ".run", "release-gate"), []byte("go\n"), 0600); err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		meta, _ := workspace.ReadMeta(task.Path)
		receipt, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
		if meta.PID == 0 && workspace.Status(string(receipt)) == "review" && strings.Contains(string(receipt), "hot reload completed") {
			prog, _ := os.ReadFile(filepath.Join(task.Path, ".run", "progress.log"))
			text := string(prog)
			if count := strings.Count(text, "phase-one-marker"); count != 1 {
				t.Fatalf("expected phase-one-marker once in progress.log (got %d):\n%s", count, text)
			}
			if !strings.Contains(text, "phase-two-marker") || !strings.Contains(text, "done.go") {
				t.Fatalf("expected phase-two-marker and done.go in adopted progress.log:\n%s", text)
			}
			if strings.Index(text, "phase-two-marker") > strings.Index(text, "phase-one-marker") {
				t.Fatalf("expected newest entry (phase-two-marker) before older entry (phase-one-marker):\n%s", text)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	meta, _ := workspace.ReadMeta(task.Path)
	receipt, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
	prog, _ := os.ReadFile(filepath.Join(task.Path, ".run", "progress.log"))
	t.Fatalf("watcher #3 did not finish adopted task: meta=%+v\nreceipt=%s\nprogress=%s", meta, receipt, prog)
}

func TestServiceStopMarkerStillInterruptsActiveExecutor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGTERM test requires Unix")
	}
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PollSeconds = 1
	cfg.QuietSeconds = 1
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	composePath := filepath.Join(p.Root, "compose.md")
	if err := os.WriteFile(composePath, []byte("---\nproject: demo\n---\nSLOW_TEST\n"), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-3 * time.Second)
	_ = os.Chtimes(composePath, past, past)

	w := startHotReloadWatcher(t, p.Root)
	var task workspace.Task
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		tasks, _ := workspace.List(p)
		if len(tasks) == 1 && tasks[0].Meta.PID != 0 {
			task = tasks[0]
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if task.Path == "" {
		_ = w.Process.Kill()
		_ = w.Wait()
		t.Fatal("slow executor did not start")
	}
	if err := workspace.AtomicWrite(filepath.Join(p.Root, ".state", "service-stop"), []byte("stop\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := w.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := w.Wait(); err != nil {
		t.Fatalf("watcher did not exit cleanly on service-stop: %v", err)
	}
	if processMatches(task.Meta.PID, task.Meta.ProcessIdentity) {
		stopOwnedProcess(task.Meta.PID, task.Meta.ProcessIdentity)
		t.Fatal("service-stop did not stop active executor")
	}
}

func TestAcquireWatcherLockRetriesUntilReleased(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "watcher.lock")
	first, err := lock.Acquire(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = first.Close()
	}()
	second, err := acquireWatcherLock(context.Background(), lockPath, 2*time.Second)
	if err != nil {
		t.Fatalf("acquireWatcherLock did not recover after release: %v", err)
	}
	_ = second.Close()
}

func TestPersistedEventStateRecoversAgyTurnFields(t *testing.T) {
	task := t.TempDir()
	runDir := filepath.Join(task, ".run")
	if err := os.MkdirAll(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	stream := strings.Join([]string{
		`{"event":"init","conversation_id":"agy-conv-99"}`,
		`{"event":"step_update","step_update":{"step_index":1,"step_type":"agent_response","state":"DONE","text_delta":"done"}}`,
		`{"event":"result","conversation_id":"agy-conv-99","result":{"status":"ERROR","response":"final answer","usage":{"total_tokens":42}}}`,
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(runDir, "stream.jsonl"), []byte(stream), 0600); err != nil {
		t.Fatal(err)
	}
	state := persistedEventState(task, workspace.Meta{Engine: "agy", RoundID: "r1"})
	if state.session != "agy-conv-99" || state.agyRawStatus != "ERROR" || !state.agyTurnComplete || state.final != "final answer" {
		t.Fatalf("unexpected persisted agy state: %+v", state)
	}
}
