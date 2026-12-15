package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const e2eFakeCodexSource = `package main
import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)
func main() {
	time.AfterFunc(30*time.Second, func() { os.Exit(2) })
	_, _ = io.ReadAll(os.Stdin)
	taskDir := os.Getenv("INBOX_TASK_DIR")
	handoff := os.Getenv("INBOX_HANDOFF_PATH")
	mode := os.Getenv("E2E_FAKE_MODE")
	fmt.Println("{\"type\":\"thread.started\",\"thread_id\":\"e2e-thread-" + filepath.Base(taskDir) + "\"}")
	fmt.Println("{\"type\":\"turn.started\"}")
	fmt.Println("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"e2e progress note\"}}")
	_ = os.WriteFile(handoff, []byte("---\nstatus: review\n---\n## Conclusion\n\nE2E task completed cleanly.\n\n## Your reply\n"), 0600)
	if mode == "early-handoff" && taskDir != "" {
		gate := filepath.Join(taskDir, ".run", "exit-gate")
		for {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":1200,\"output_tokens\":300}}")
}
`

func buildE2EBinaries(t *testing.T) (inboxBin, fakeCLIBin string) {
	t.Helper()
	binDir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	inboxBin = filepath.Join(binDir, "inbox"+ext)
	if out, err := exec.Command("go", "build", "-o", inboxBin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build inbox binary: %v\n%s", err, out)
	}
	fakeSrc := filepath.Join(binDir, "fake-codex.go")
	if err := os.WriteFile(fakeSrc, []byte(e2eFakeCodexSource), 0600); err != nil {
		t.Fatal(err)
	}
	fakeCLIBin = filepath.Join(binDir, "fake-codex"+ext)
	if out, err := exec.Command("go", "build", "-o", fakeCLIBin, fakeSrc).CombinedOutput(); err != nil {
		t.Fatalf("build fake codex: %v\n%s", err, out)
	}
	return inboxBin, fakeCLIBin
}

func setupE2EWorkspace(t *testing.T, fakeCLI string) (string, workspace.Paths) {
	t.Helper()
	root := t.TempDir()
	projDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	cfg.Unattended = true
	cfg.Notifications = false
	cfg.PollSeconds = 1
	cfg.QuietSeconds = 1
	cfg.DefaultExecutor = "codex"
	cfg.Projects = map[string]string{"demo": projDir}
	cfg.Engines["codex"] = settings.Engine{Command: fakeCLI, Model: "test-model", ReasoningEffort: "high"}
	cfg.Subtask = settings.SubtaskConfig{Engine: "codex", Model: "test-light", Effort: "medium", MaxConcurrent: 2}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	return root, p
}

func TestE2ESubmitSingleWriteHandoffAndExitNoRewrite(t *testing.T) {
	inboxBin, fakeCLI := buildE2EBinaries(t)
	root, p := setupE2EWorkspace(t, fakeCLI)

	if out, err := exec.Command(inboxBin, "--workspace", root, "submit", "--id", "e2e-single", "--project", "demo", "Verify single write").CombinedOutput(); err != nil {
		t.Fatalf("inbox submit: %v\n%s", err, out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	daemon := exec.CommandContext(ctx, inboxBin, "--workspace", root, "run")
	daemon.Env = append(os.Environ(), "E2E_FAKE_MODE=early-handoff")
	if err := daemon.Start(); err != nil {
		t.Fatalf("start inbox run: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = daemon.Process.Kill()
		_ = daemon.Wait()
	})

	taskDir := p.Task("e2e-single")
	receiptPath := filepath.Join(taskDir, "receipt.md")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(receiptPath)
		if err == nil && workspace.Status(string(raw)) == "review" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	published, err := os.ReadFile(receiptPath)
	if err != nil || workspace.Status(string(published)) != "review" {
		t.Fatalf("early handoff did not publish review receipt: err=%v body=%s", err, published)
	}
	stamp := time.Now().Add(-20 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(receiptPath, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	// Release fake CLI to complete and exit; receipt.md must stay untouched.
	if err := os.WriteFile(filepath.Join(taskDir, ".run", "exit-gate"), []byte("go\n"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		meta, err := workspace.ReadMeta(taskDir)
		if err == nil && meta.PID == 0 && meta.HandedBack {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	meta, err := workspace.ReadMeta(taskDir)
	if err != nil || meta.PID != 0 || !meta.HandedBack {
		t.Fatalf("task did not finish cleanly after early handoff: meta=%+v err=%v", meta, err)
	}
	after, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(published) {
		t.Fatalf("receipt.md rewritten after process exit:\n%s", after)
	}
	info, err := os.Stat(receiptPath)
	if err != nil || !info.ModTime().Equal(stamp) {
		t.Fatalf("receipt.md ModTime changed after exit: got %v want %v", info.ModTime(), stamp)
	}
	chatRaw, err := os.ReadFile(filepath.Join(taskDir, ".run", "chat.md"))
	if err != nil || !strings.Contains(string(chatRaw), "E2E task completed cleanly.") || strings.Contains(string(chatRaw), "<!-- inbox-session:start -->") {
		t.Fatalf("chat.md missing cleaned entry or leaked session block: err=%v\n%s", err, chatRaw)
	}
}

func TestE2EConcurrentSubtaskSpawnWaitAndCompatDoctor(t *testing.T) {
	inboxBin, fakeCLI := buildE2EBinaries(t)
	root, p := setupE2EWorkspace(t, fakeCLI)

	parentDir := p.Task("parent-e2e")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "request.md"), []byte("Parent request\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(parentDir, workspace.Meta{Project: "demo", Engine: "codex"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "receipt.md"), []byte(workspace.Receipt("needs-you", "en", "Waiting on shards.")), 0644); err != nil {
		t.Fatal(err)
	}

	// Spawn 4 subtasks concurrently using the compiled CLI binary.
	const count = 4
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 1; i <= count; i++ {
		wg.Add(1)
		idx := i
		go func() {
			defer wg.Done()
			id := "shard-" + strconv.Itoa(idx)
			cmd := exec.Command(inboxBin, "--workspace", root, "subtask", "spawn", "--parent", "parent-e2e", "--id", id, "Process shard "+id)
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- err
				t.Logf("subtask spawn %s failed: %s", id, out)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent subtask spawn failed: %v", err)
	}

	refs, err := workspace.ReadSubtasks(parentDir)
	if err != nil || len(refs) != count {
		t.Fatalf("expected %d recorded subtasks, got %d (err=%v)", count, len(refs), err)
	}

	if out, err := exec.Command(inboxBin, "--workspace", root, "run", "--once").CombinedOutput(); err != nil {
		t.Fatalf("inbox run --once: %v\n%s", err, out)
	}
	waitOut, err := exec.Command(inboxBin, "--workspace", root, "subtask", "wait", "--parent", "parent-e2e", "--archive", "--timeout", "10s", "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("subtask wait: %v\n%s", err, waitOut)
	}
	var waited []subtaskWaitResult
	if err := json.Unmarshal(waitOut, &waited); err != nil {
		t.Fatalf("unmarshal wait output: %v\n%s", err, waitOut)
	}
	if len(waited) != count {
		t.Fatalf("expected %d wait results, got %d", count, len(waited))
	}
	for _, r := range waited {
		if r.Status != "closed" || !r.Archived {
			t.Fatalf("unexpected subtask result: %+v", r)
		}
	}
	for _, view := range []string{"action", "done"} {
		if entries, _ := filepath.Glob(filepath.Join(root, view, "*shard-*")); len(entries) > 0 {
			t.Fatalf("auto-archived subtask leaked into %s/: %v", view, entries)
		}
	}
	repeatOut, err := exec.Command(inboxBin, "--workspace", root, "subtask", "wait", "--parent", "parent-e2e", "--timeout", "10s", "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("repeat subtask wait: %v\n%s", err, repeatOut)
	}
	var repeat []subtaskWaitResult
	if err := json.Unmarshal(repeatOut, &repeat); err != nil || len(repeat) != 0 {
		t.Fatalf("expected 0 uncollected subtasks on repeat wait, got %+v err=%v", repeat, err)
	}
	explicitOut, err := exec.Command(inboxBin, "--workspace", root, "subtask", "wait", "--timeout", "10s", "--json", "shard-1").CombinedOutput()
	if err != nil {
		t.Fatalf("explicit subtask wait: %v\n%s", err, explicitOut)
	}
	var explicit []subtaskWaitResult
	if err := json.Unmarshal(explicitOut, &explicit); err != nil || len(explicit) != 1 || explicit[0].ID != "shard-1" || explicit[0].Status != "closed" {
		t.Fatalf("unexpected explicit subtask wait result: %+v err=%v", explicit, err)
	}

	// Seed a legacy-format archived task and run read-only `doctor --compat`.
	legacyDir := p.Task("legacy-task")
	if err := os.MkdirAll(filepath.Join(legacyDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	legacyReceipt := "---\nstatus: closed\nupdated: \"2025-11-01T10:00:00Z\"\n---\n## Conclusion\n\nLegacy done.\n\n## Your reply\n"
	if err := os.WriteFile(filepath.Join(legacyDir, "receipt.md"), []byte(legacyReceipt), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(legacyDir, workspace.Meta{Project: "demo", Updated: "2025-11-01T10:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	compatOut, err := exec.Command(inboxBin, "--workspace", root, "doctor", "--compat").CombinedOutput()
	if err != nil || !strings.Contains(string(compatOut), "[ok] all tasks") {
		t.Fatalf("doctor --compat failed on valid + legacy tasks: err=%v\n%s", err, compatOut)
	}

	// Inject a corrupt task and confirm `doctor --compat` fails loudly.
	badDir := p.Task("corrupt-task")
	if err := os.MkdirAll(filepath.Join(badDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "receipt.md"), []byte("---\nstatus: bogus\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	badOut, err := exec.Command(inboxBin, "--workspace", root, "doctor", "--compat").CombinedOutput()
	if err == nil || !strings.Contains(string(badOut), "corrupt-task") {
		t.Fatalf("expected doctor --compat to catch corrupt-task, err=%v out=%s", err, badOut)
	}
}
