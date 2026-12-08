package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestStripManualSendMarker(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		want   string
		wantOK bool
	}{
		{"plain draft", "still typing...", "", false},
		{"only marker", "/send\n", "", false},
		{"marker on last line", "Ship it\n/send\n", "Ship it", true},
		{"uppercase marker with blank lines", "Line 1\nLine 2\n\n  /SEND  \n", "Line 1\nLine 2", true},
		{"marker in middle is not end", "/send\nmore text", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := stripManualSendMarker(tc.input)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("stripManualSendMarker(%q) = (%q, %v), want (%q, %v)", tc.input, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestManualSubmitModeHoldsDraftsUntilExplicitlySent(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"default": root}
	cfg.DefaultProject = "default"
	cfg.SubmitMode = "manual"
	cfg.QuietSeconds = 1

	svc := &Service{paths: p}

	// 1. Auto-saved draft in new.md must NOT be picked up in manual mode even after quiet_seconds.
	composePath := filepath.Join(root, "new.md")
	if err := os.WriteFile(composePath, []byte("---\nproject: auto\n---\nHalf-typed task draft\n"), 0644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(composePath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := svc.intakeSource(context.Background(), cfg, composePath, true); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("expected 0 tasks from unmarked new.md draft in manual mode, got %d", len(tasks))
	}

	// 2. Auto-saved draft under ## Reply in receipt.md must NOT be dispatched in manual mode.
	taskDir := p.Task("demo-manual")
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte("---\nproject: default\n---\nInitial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Title: "demo-manual", Project: "default", Engine: cfg.DefaultExecutor}); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	draftReceipt := workspace.Receipt("needs-you", "en", "Ready") + "Half-typed reply\n"
	if err := workspace.AtomicWrite(receiptPath, []byte(draftReceipt), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(receiptPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	tObj := workspace.Task{ID: "demo-manual", Path: taskDir, Status: "needs-you"}
	if err := svc.task(context.Background(), cfg, tObj); err != nil {
		t.Fatal(err)
	}
	meta, err := workspace.ReadMeta(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Pending != "" {
		t.Fatalf("expected unmarked receipt draft to stay unsent in manual mode, got Pending=%q", meta.Pending)
	}

	// 3. Stale view file with unmarked draft must NOT be recovered as a sent reply in manual mode.
	stalePath := filepath.Join(root, "action", "demo-manual.md")
	if err := os.MkdirAll(filepath.Dir(stalePath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stalePath, []byte(draftReceipt), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(stalePath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	recovered, err := svc.recoverStaleViewReply(cfg, stalePath, draftReceipt, tObj)
	if err != nil {
		t.Fatal(err)
	}
	if recovered {
		t.Fatalf("expected unmarked stale draft not to be recovered in manual mode")
	}
}
