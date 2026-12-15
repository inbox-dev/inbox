package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestSubtaskCLISpawnWaitAndList(t *testing.T) {
	root := t.TempDir()
	projDir := filepath.Join(root, "proj")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.DefaultExecutor = "agy"
	cfg.Projects = map[string]string{"demo": projDir}
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "model-pro", ReasoningEffort: "xhigh"}
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "codex-default", ReasoningEffort: "high"}
	cfg.Subtask = settings.SubtaskConfig{Model: "model-light", Effort: "medium"}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	parentDir := p.Task("parent-cli")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(parentDir, workspace.Meta{Project: "demo"}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("INBOX_TASK_ID", "parent-cli")
	t.Setenv("INBOX_TASK_DIR", parentDir)

	promptFile := filepath.Join(root, "shard.md")
	if err := os.WriteFile(promptFile, []byte("Audit batch A carefully."), 0600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if err := run([]string{"--workspace", root, "subtask", "spawn", "--id", "shard-a", "--file", promptFile, "--json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("subtask spawn failed: %v %s", err, errOut.String())
	}
	var spawned subtaskSpawnResult
	if err := json.Unmarshal(out.Bytes(), &spawned); err != nil {
		t.Fatalf("unmarshal spawn result: %v (%s)", err, out.String())
	}
	if spawned.ID != "shard-a" || spawned.Parent != "parent-cli" || spawned.Project != "demo" || spawned.Model != "model-light" || spawned.Effort != "medium" {
		t.Fatalf("unexpected spawn result: %+v", spawned)
	}
	// Overriding only --engine must report the overridden engine's own model and effort.
	out.Reset()
	if err := run([]string{"--workspace", root, "subtask", "spawn", "--id", "shard-codex", "--engine", "codex", "--json", "Audit with codex"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("cross-engine subtask spawn failed: %v %s", err, errOut.String())
	}
	var spawnedCodex subtaskSpawnResult
	if err := json.Unmarshal(out.Bytes(), &spawnedCodex); err != nil {
		t.Fatalf("unmarshal cross-engine spawn result: %v (%s)", err, out.String())
	}
	if spawnedCodex.Engine != "codex" || spawnedCodex.Model != "codex-default" || spawnedCodex.Effort != "high" {
		t.Fatalf("unexpected cross-engine spawn result: %+v", spawnedCodex)
	}
	qRaw, err := os.ReadFile(spawned.QueuePath)
	if err != nil {
		t.Fatal(err)
	}
	fm, body := workspace.ReadDocument(string(qRaw))
	if fm["parent"] != "parent-cli" || fm["project"] != "demo" || strings.TrimSpace(body) != "Audit batch A carefully." {
		t.Fatalf("unexpected queue file: fm=%+v body=%q", fm, body)
	}

	// Simulate daemon completing shard-a shortly after wait begins.
	childDir := p.Task("shard-a")
	if err := os.MkdirAll(filepath.Join(childDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(childDir, workspace.Meta{Parent: "parent-cli", Project: "demo", Engine: "agy", Model: "model-light", Effort: "medium", PID: 1234}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childDir, "receipt.md"), []byte(workspace.Receipt("running", "zh", "运行中。")), 0644); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(120 * time.Millisecond)
		_ = workspace.WriteMeta(childDir, workspace.Meta{Parent: "parent-cli", Project: "demo", Engine: "agy", Model: "model-light", Effort: "medium", PID: 0, HandedBack: true})
		_ = workspace.AtomicWrite(filepath.Join(childDir, "receipt.md"), []byte(workspace.Receipt("review", "zh", "批次 A 无异常。")), 0644)
	}()

	out.Reset()
	errOut.Reset()
	if err := run([]string{"--workspace", root, "subtask", "wait", "--archive", "--poll", "50ms", "--timeout", "5s", "--json", "shard-a"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("subtask wait failed: %v %s", err, errOut.String())
	}
	var waited []subtaskWaitResult
	if err := json.Unmarshal(out.Bytes(), &waited); err != nil {
		t.Fatalf("unmarshal wait result: %v (%s)", err, out.String())
	}
	if len(waited) != 1 || waited[0].ID != "shard-a" || waited[0].Status != "review" || !waited[0].Archived || !strings.Contains(waited[0].Conclusion, "批次 A 无异常") {
		t.Fatalf("unexpected wait result: %+v", waited)
	}
	// Verify close reply was queued for auto-archive.
	inboxEntries, err := os.ReadDir(filepath.Join(childDir, ".run", "reply-inbox"))
	if err != nil || len(inboxEntries) != 1 {
		t.Fatalf("expected 1 queued close reply, got %v err=%v", inboxEntries, err)
	}

	out.Reset()
	if err := run([]string{"--workspace", root, "subtask", "list", "--json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("subtask list failed: %v", err)
	}
	if !strings.Contains(out.String(), `"id": "shard-a"`) {
		t.Fatalf("subtask list missing shard-a: %s", out.String())
	}
}

func TestSubtaskWaitParentCollectsAutoArchivedSubtasksOnce(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	parentDir := p.Task("parent-wave")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(parentDir, workspace.Meta{Project: "demo"}); err != nil {
		t.Fatal(err)
	}

	seedClosed := func(id, body string) {
		t.Helper()
		dir := p.Task(id)
		if err := os.MkdirAll(filepath.Join(dir, ".run"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := workspace.WriteMeta(dir, workspace.Meta{Parent: "parent-wave", Project: "demo", HandedBack: true}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "receipt.md"), []byte(workspace.Receipt("closed", "en", body)), 0644); err != nil {
			t.Fatal(err)
		}
		if err := workspace.RecordSubtask(parentDir, id); err != nil {
			t.Fatal(err)
		}
	}
	seedClosed("wave1-a", "Wave 1 A result.")
	seedClosed("wave1-b", "Wave 1 B result.")

	var out, errOut bytes.Buffer
	if err := run([]string{"--workspace", root, "subtask", "wait", "--parent", "parent-wave", "--json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("wave 1 wait failed: %v %s", err, errOut.String())
	}
	var wave1 []subtaskWaitResult
	if err := json.Unmarshal(out.Bytes(), &wave1); err != nil {
		t.Fatalf("unmarshal wave 1: %v (%s)", err, out.String())
	}
	if len(wave1) != 2 || wave1[0].ID != "wave1-a" || wave1[1].ID != "wave1-b" || !wave1[0].Archived || !wave1[1].Archived {
		t.Fatalf("unexpected wave 1 results: %+v", wave1)
	}

	// Second --parent wait skips already-collected subtasks.
	out.Reset()
	errOut.Reset()
	if err := run([]string{"--workspace", root, "subtask", "wait", "--parent", "parent-wave", "--json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("repeat wait failed: %v %s", err, errOut.String())
	}
	var empty []subtaskWaitResult
	if err := json.Unmarshal(out.Bytes(), &empty); err != nil || len(empty) != 0 {
		t.Fatalf("expected 0 uncollected subtasks, got %+v err=%v", empty, err)
	}

	// Wave 2 collects only the new auto-archived subtask.
	seedClosed("wave2-a", "Wave 2 A result.")
	out.Reset()
	errOut.Reset()
	if err := run([]string{"--workspace", root, "subtask", "wait", "--parent", "parent-wave", "--json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("wave 2 wait failed: %v %s", err, errOut.String())
	}
	var wave2 []subtaskWaitResult
	if err := json.Unmarshal(out.Bytes(), &wave2); err != nil || len(wave2) != 1 || wave2[0].ID != "wave2-a" {
		t.Fatalf("unexpected wave 2 results: %+v err=%v", wave2, err)
	}

	// Explicit ID still reads an already-collected archived subtask.
	out.Reset()
	errOut.Reset()
	if err := run([]string{"--workspace", root, "subtask", "wait", "--json", "wave1-a"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("explicit wait failed: %v %s", err, errOut.String())
	}
	var explicit []subtaskWaitResult
	if err := json.Unmarshal(out.Bytes(), &explicit); err != nil || len(explicit) != 1 || explicit[0].ID != "wave1-a" || !strings.Contains(explicit[0].Conclusion, "Wave 1 A result.") {
		t.Fatalf("unexpected explicit result: %+v err=%v", explicit, err)
	}
}
