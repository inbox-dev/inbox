package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestSweepClosedStreamsRemovesExpiredRawStreamsAndPreservesLogs(t *testing.T) {
	cfg := settings.Config{ScratchDays: 14}
	svc := &Service{}

	// 1. Expired closed task using meta.Updated (RFC3339).
	expired := t.TempDir()
	runDir := filepath.Join(expired, ".run")
	roundsDir := filepath.Join(runDir, "rounds")
	if err := os.MkdirAll(roundsDir, 0700); err != nil {
		t.Fatal(err)
	}
	mustWrite := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(runDir, "stream.jsonl"), "{}\n")
	mustWrite(filepath.Join(runDir, "raw.jsonl"), "{}\n")
	mustWrite(filepath.Join(runDir, "progress.log"), "12:00:00 ok\n")
	mustWrite(filepath.Join(runDir, "chat.md"), "hello\n")
	mustWrite(filepath.Join(runDir, "session.json"), "{}\n")
	mustWrite(filepath.Join(roundsDir, "1-stream.jsonl"), "{}\n")
	mustWrite(filepath.Join(roundsDir, "1-receipt.md"), "round 1\n")
	mustWrite(filepath.Join(roundsDir, "1-stderr.log"), "warn\n")

	oldMeta := workspace.Meta{Updated: time.Now().Add(-15 * 24 * time.Hour).UTC().Format(time.RFC3339)}
	if err := svc.sweepClosedStreams(expired, cfg, oldMeta); err != nil {
		t.Fatalf("sweepClosedStreams failed: %v", err)
	}
	for _, gone := range []string{
		filepath.Join(runDir, "stream.jsonl"),
		filepath.Join(runDir, "raw.jsonl"),
		filepath.Join(roundsDir, "1-stream.jsonl"),
	} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted, err=%v", gone, err)
		}
	}
	for _, kept := range []string{
		filepath.Join(runDir, "progress.log"),
		filepath.Join(runDir, "chat.md"),
		filepath.Join(runDir, "session.json"),
		filepath.Join(roundsDir, "1-receipt.md"),
		filepath.Join(roundsDir, "1-stderr.log"),
	} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to be preserved, err=%v", kept, err)
		}
	}

	// 2. Migrated closed task without meta.Updated falls back to receipt frontmatter updated.
	migrated := t.TempDir()
	migRun := filepath.Join(migrated, ".run")
	if err := os.MkdirAll(migRun, 0700); err != nil {
		t.Fatal(err)
	}
	oldStamp := time.Now().Add(-20 * 24 * time.Hour).Format("2006-01-02 15:04")
	mustWrite(filepath.Join(migrated, "receipt.md"), "---\nstatus: \"closed\"\nupdated: \""+oldStamp+"\"\n---\n## 结论\nDone\n")
	mustWrite(filepath.Join(migRun, "stream.jsonl"), "{}\n")
	mustWrite(filepath.Join(migRun, "progress.log"), "keep me\n")
	if err := svc.sweepClosedStreams(migrated, cfg, workspace.Meta{}); err != nil {
		t.Fatalf("sweepClosedStreams (migrated) failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(migRun, "stream.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("expected migrated expired stream.jsonl to be deleted, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(migRun, "progress.log")); err != nil {
		t.Fatalf("expected migrated progress.log to be preserved, err=%v", err)
	}

	// 3. Recently closed task keeps its raw streams until ScratchDays expires.
	recent := t.TempDir()
	recRun := filepath.Join(recent, ".run")
	if err := os.MkdirAll(recRun, 0700); err != nil {
		t.Fatal(err)
	}
	mustWrite(filepath.Join(recRun, "stream.jsonl"), "{}\n")
	recentMeta := workspace.Meta{Updated: time.Now().Add(-3 * 24 * time.Hour).UTC().Format(time.RFC3339)}
	if err := svc.sweepClosedStreams(recent, cfg, recentMeta); err != nil {
		t.Fatalf("sweepClosedStreams (recent) failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(recRun, "stream.jsonl")); err != nil {
		t.Fatalf("expected recent closed stream.jsonl to be kept, err=%v", err)
	}
}
