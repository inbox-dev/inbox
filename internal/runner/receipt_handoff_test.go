package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func installHandoffFake(t *testing.T, p workspace.Paths, _ string, failAfterHandoff bool) {
	t.Helper()
	source := fakeSource
	marker := "\n fmt.Println("
	index := strings.LastIndex(source, marker)
	if index < 0 {
		t.Fatal("fake Codex completion marker missing")
	}
	name := "fake-handoff-ok"
	afterWrite := "\n if !resume {time.Sleep(4*time.Second)}"
	if failAfterHandoff {
		name = "fake-handoff-fail"
		afterWrite = "\n if !resume {time.Sleep(4*time.Second);os.Exit(1)}"
	}
	source = source[:index] + afterWrite + source[index:]
	bin := buildCachedFakeBinary(t, name, source)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	engine := cfg.Engines["codex"]
	engine.Command = bin
	cfg.Engines["codex"] = engine
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
}

func startHandoffTask(t *testing.T, p workspace.Paths) workspace.Task {
	t.Helper()
	source := filepath.Join(p.Root, "new.md")
	if err := os.WriteFile(source, []byte("---\nproject: demo\n---\nHandoff test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-4 * time.Second)
	if err := os.Chtimes(source, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("task not started: %+v %v", tasks, err)
	}
	draft := filepath.Join(tasks[0].Path, ".run", "next-receipt.md")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(draft); err == nil {
			return tasks[0]
		}
		if time.Now().After(deadline) {
			t.Fatal("fake Codex did not write handoff")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func backdateHandoff(t *testing.T, task workspace.Task, content string) {
	t.Helper()
	draft := filepath.Join(task.Path, ".run", "next-receipt.md")
	if err := os.WriteFile(draft, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Second)
	if err := os.Chtimes(draft, old, old); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteHandoffPublishesBeforeProcessExitAndReplyResumes(t *testing.T) {
	p, binary := setup(t)
	installHandoffFake(t, p, binary, false)
	task := startHandoffTask(t, p)
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	// The freshly written file must remain private for its 250 ms quiet period.
	if got, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md")); workspace.Status(string(got)) != "running" {
		t.Fatalf("published before file settled: %s", got)
	}
	time.Sleep(300 * time.Millisecond)
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
	meta, _ := workspace.ReadMeta(task.Path)
	if workspace.Status(string(got)) != "review" || !strings.Contains(string(got), "first round") || meta.PID == 0 || !meta.HandedBack || meta.SessionID != "fake-thread-1" {
		t.Fatalf("handoff did not publish while process is owned: status=%q meta=%+v", workspace.Status(string(got)), meta)
	}
	if err := appendReceipt(filepath.Join(task.Path, "receipt.md"), "Continue please"); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(filepath.Join(task.Path, "receipt.md"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, _ = os.ReadFile(filepath.Join(task.Path, "receipt.md"))
		meta, _ = workspace.ReadMeta(task.Path)
		if strings.Contains(string(got), "second round") && meta.Round == 2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("handoff reply did not resume same session: meta=%+v receipt=%s", meta, got)
}

func TestPartialAndAgentFilledHandoffsStayPrivate(t *testing.T) {
	p, binary := setup(t)
	installHandoffFake(t, p, binary, false)
	task := startHandoffTask(t, p)
	for _, content := range []string{
		"---\nstatus: review\n---\n## 结论\npartial\n",
		"---\nstatus: review\n---\n## 结论\ncomplete\n\n## 你的答复\nclose\n",
	} {
		backdateHandoff(t, task, content)
		if err := Tick(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
		if workspace.Status(string(got)) != "running" {
			t.Fatalf("invalid handoff published: %s", got)
		}
	}
	backdateHandoff(t, task, "---\nstatus: review\n---\n## 结论\ncomplete\n\n## 你的答复\n")
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
	if workspace.Status(string(got)) != "review" {
		t.Fatalf("complete handoff was not published: %s", got)
	}
}

func TestProcessFailureAfterHandoffPreservesResult(t *testing.T) {
	p, binary := setup(t)
	installHandoffFake(t, p, binary, true)
	task := startHandoffTask(t, p)
	backdateHandoff(t, task, "---\nstatus: review\n---\n## 结论\nDelivered result\n\n## 你的答复\n")
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
		meta, _ := workspace.ReadMeta(task.Path)
		if workspace.Status(string(got)) == "needs-you" && meta.PID == 0 {
			if !strings.Contains(string(got), "Delivered result") || !strings.Contains(string(got), "verify the delivered result") {
				t.Fatalf("failed process lost handoff or warning: %s", got)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("failed process did not flag its already delivered handoff")
}

func TestLostProcessAfterHandoffKeepsDeliveredReceipt(t *testing.T) {
	p, _ := setup(t)
	task := p.Task("handed-back")
	if err := os.MkdirAll(filepath.Join(task, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(task, "request.md"), []byte("---\nproject: demo\n---\nCheck handoff\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(task, "receipt.md"), []byte(workspace.Receipt("review", "en", "Delivered result")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(task, workspace.Meta{Project: "demo", PID: 123456, HandedBack: true, HandoffStatus: "review"}); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(task, "receipt.md"))
	meta, _ := workspace.ReadMeta(task)
	if workspace.Status(string(got)) != "needs-you" || meta.PID != 0 || !strings.Contains(string(got), "Delivered result") || !strings.Contains(string(got), "verify the delivered result") {
		t.Fatalf("lost process recovery failed: meta=%+v receipt=%s", meta, got)
	}
}

func TestShutdownAfterHandoffKeepsDeliveredReceipt(t *testing.T) {
	p, binary := setup(t)
	installHandoffFake(t, p, binary, false)
	task := startHandoffTask(t, p)
	backdateHandoff(t, task, "---\nstatus: review\n---\n## 结论\nDelivered result\n\n## 你的答复\n")
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	instance(p).stopAndDrain()
	got, _ := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
	meta, _ := workspace.ReadMeta(task.Path)
	if workspace.Status(string(got)) != "review" || meta.PID != 0 || !strings.Contains(string(got), "Delivered result") {
		t.Fatalf("shutdown changed a delivered receipt: meta=%+v receipt=%s", meta, got)
	}
}
