package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func assertHardlinkToReceipt(t *testing.T, viewPath, receiptPath string) {
	t.Helper()
	viewInfo, err := os.Lstat(viewPath)
	if err != nil {
		t.Fatalf("stat view %s: %v", viewPath, err)
	}
	if !viewInfo.Mode().IsRegular() {
		t.Fatalf("expected regular hardlink at %s, got mode %v", viewPath, viewInfo.Mode())
	}
	receiptInfo, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatalf("stat receipt %s: %v", receiptPath, err)
	}
	if !os.SameFile(viewInfo, receiptInfo) {
		t.Fatalf("view %s is not hard-linked to canonical receipt %s", viewPath, receiptPath)
	}
}

func TestStatusViewsFollowStableReceipts(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(p.Task("example"), "receipt.md")
	if err := AtomicWrite(receipt, []byte(Receipt("needs-you", "en", "Review this")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	// Empty later/ should auto-hide so the workspace root stays uncluttered.
	if _, err := os.Lstat(filepath.Join(p.Root, "later")); !os.IsNotExist(err) {
		t.Fatalf("empty later/ should be auto-hidden, err=%v", err)
	}
	old := filepath.Join(p.Root, "action", "example.md")
	assertHardlinkToReceipt(t, old, receipt)
	if err := WriteMeta(p.Task("example"), Meta{Title: "review-design", Project: "inbox"}); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatalf("provisional display link remained: %v", err)
	}
	old = filepath.Join(p.Root, "action", "review-design.md")
	assertHardlinkToReceipt(t, old, receipt)
	if err := AtomicWrite(receipt, []byte(Receipt("review", "en", "Done")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatalf("old status link remained: %v", err)
	}
	newLink := filepath.Join(p.Root, "done", "review-design.md")
	assertHardlinkToReceipt(t, newLink, receipt)
	if _, err := os.Stat(receipt); err != nil {
		t.Fatal("canonical receipt moved or deleted", err)
	}
}

func TestProjectReviewViewArchiveAndReclassification(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(p.Task("ship-dual-views"), "receipt.md")
	if err := AtomicWrite(receipt, []byte(Receipt("closed", "en", "Shipped work and project review views.")), 0600); err != nil {
		t.Fatal(err)
	}
	meta := Meta{
		Title:   "ship-dual-views",
		Project: "inbox",
		Fault:   "historical transient error",
		Updated: "2026-11-26T09:00:00Z",
	}
	if err := WriteMeta(p.Task("ship-dual-views"), meta); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	// A closed task with historical fault metadata must never leak into action/.
	if _, err := os.Lstat(filepath.Join(p.Root, "action", "error-ship-dual-views.md")); !os.IsNotExist(err) {
		t.Fatalf("closed task leaked into action/: %v", err)
	}

	// Closed task is projected under projects/inbox/archive/2026-11/26-ship-dual-views.md
	archiveLink := filepath.Join(p.Root, "projects", "inbox", "archive", "2026-11", "26-ship-dual-views.md")
	assertHardlinkToReceipt(t, archiveLink, receipt)
	if got := ViewTarget(p, "", "ship-dual-views", "closed", meta); got != archiveLink {
		t.Fatalf("ViewTarget(closed) = %q, want %q", got, archiveLink)
	}

	// Both per-project INDEX.md and root projects/INDEX.md are generated.
	projIndex, err := os.ReadFile(filepath.Join(p.Root, "projects", "inbox", "INDEX.md"))
	if err != nil || !strings.Contains(string(projIndex), "26-ship-dual-views.md") || !strings.Contains(string(projIndex), "Shipped work and project review views.") {
		t.Fatalf("project INDEX.md missing archive entry: err=%v content=%s", err, projIndex)
	}
	rootIndex, err := os.ReadFile(filepath.Join(p.Root, "projects", "INDEX.md"))
	if err != nil || !strings.Contains(string(rootIndex), "[inbox](inbox/INDEX.md)") {
		t.Fatalf("root projects/INDEX.md missing project overview: err=%v content=%s", err, rootIndex)
	}

	// Reclassifying via receipt frontmatter moves the archive link cleanly.
	reclassified := Document(map[string]string{"status": "closed", "project": "web", "updated": "2026-11-26T09:00:00Z"}, "## Conclusion\n\nMoved to web.\n\n## Your reply\n")
	if err := AtomicWrite(receipt, []byte(reclassified), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(archiveLink); !os.IsNotExist(err) {
		t.Fatalf("old archive link should be pruned after project reclassification, err=%v", err)
	}
	movedLink := filepath.Join(p.Root, "projects", "web", "archive", "2026-11", "26-ship-dual-views.md")
	assertHardlinkToReceipt(t, movedLink, receipt)

	projects, err := ListProjects(p)
	if err != nil || len(projects) < 1 {
		t.Fatalf("ListProjects failed: %+v %v", projects, err)
	}
}

func TestSchedulesIndexListsActiveAndArchivedRuns(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}

	activeDir := p.Task("jai-daily-review-20261221")
	if err := WriteMeta(activeDir, Meta{
		Project:  "j-ai",
		Schedule: "jai-daily-review",
		Updated:  "2026-12-21 22:10:00",
	}); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(activeDir, "receipt.md"), []byte(Document(map[string]string{
		"status":  "review",
		"project": "j-ai",
		"updated": "2026-12-21T22:10:00Z",
	}, "## Conclusion\n\nAll clean.\n\n## Your reply\n")), 0600); err != nil {
		t.Fatal(err)
	}

	quietDir := p.Task("dreaming-nightly-20261221")
	if err := WriteMeta(quietDir, Meta{
		Project:  "_general",
		Schedule: "dreaming-nightly",
		Updated:  "2026-12-21 22:05:00",
	}); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(quietDir, "receipt.md"), []byte(Document(map[string]string{
		"status":  "closed",
		"project": "_general",
		"updated": "2026-12-21T22:05:00Z",
	}, "## Conclusion\n\nQUIET\n\n## Your reply\n")), 0600); err != nil {
		t.Fatal(err)
	}

	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}

	schedIndex, err := os.ReadFile(filepath.Join(p.Root, "projects", "SCHEDULES.md"))
	if err != nil {
		t.Fatalf("projects/SCHEDULES.md missing: %v", err)
	}
	content := string(schedIndex)
	for _, want := range []string{
		"`jai-daily-review`",
		"[jai-daily-review-20261221](../done/jai-daily-review-20261221.md)",
		"`dreaming-nightly`",
		"[dreaming-nightly-20261221](_general/archive/2026-12/21-dreaming-nightly-20261221.md)",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("SCHEDULES.md missing %q:\n%s", want, content)
		}
	}
	rootIndex, err := os.ReadFile(filepath.Join(p.Root, "projects", "INDEX.md"))
	if err != nil || !strings.Contains(string(rootIndex), "[SCHEDULES.md](SCHEDULES.md)") {
		t.Fatalf("projects/INDEX.md missing SCHEDULES.md link: err=%v content=%s", err, rootIndex)
	}
}

func TestPortableViewsConflictDoesNotBlockOtherTasks(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(p.Task("alpha"), "receipt.md"), []byte(Receipt("needs-you", "en", "Alpha")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(p.Task("beta"), "receipt.md"), []byte(Receipt("running", "en", "Beta")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	conflict := filepath.Join(p.Root, "action", "alpha.md")
	if err := os.Remove(conflict); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(conflict, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(p.Task("beta"), "receipt.md"), []byte(Receipt("needs-you", "en", "Beta done")), 0600); err != nil {
		t.Fatal(err)
	}
	err := SyncViews(p)
	if err == nil || !strings.Contains(err.Error(), "alpha.md already exists; preserved") {
		t.Fatalf("expected conflict error for alpha.md, got: %v", err)
	}
	if data, readErr := os.ReadFile(conflict); readErr != nil || string(data) != "keep me" {
		t.Fatalf("conflicting file modified: %q %v", data, readErr)
	}
	if _, err := os.Stat(filepath.Join(p.Root, "action", "beta.md")); err != nil {
		t.Fatalf("beta.md was blocked by alpha conflict: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(p.Root, "doing", "beta.md")); !os.IsNotExist(err) {
		t.Fatalf("stale doing/beta.md survived: %v", err)
	}
}

func TestNumberedViewStyleAndCleanup(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(p.Task("pending-abc"), "receipt.md")
	if err := AtomicWrite(receipt, []byte(Receipt("review", "en", "Done")), 0600); err != nil {
		t.Fatal(err)
	}
	meta := Meta{Title: "fix-login"}
	if err := WriteMeta(p.Task("pending-abc"), meta); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p, "natural"); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(p.Root, "2-done", "fix-login.md")
	if got := ViewTarget(p, "numbered", "pending-abc", "review", meta); got != expected {
		t.Fatalf("ViewTarget = %q, want %q", got, expected)
	}
	for _, oldDir := range []string{"action", "doing", "done", "later"} {
		if _, err := os.Lstat(filepath.Join(p.Root, oldDir)); !os.IsNotExist(err) {
			t.Fatalf("inactive empty view dir %s should be cleaned up, err=%v", oldDir, err)
		}
	}
	for _, newDir := range []string{"0-action", "1-doing", "2-done"} {
		if info, err := os.Stat(filepath.Join(p.Root, newDir)); err != nil || !info.IsDir() {
			t.Fatalf("numbered view dir %s missing: %v", newDir, err)
		}
	}
}

func TestHardlinkViewsUpgradeLegacySymlinksAndRelinkOnWriteReceipt(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(p.Task("alpha"), "receipt.md")
	if err := AtomicWrite(receipt, []byte(Receipt("needs-you", "en", "Initial")), 0600); err != nil {
		t.Fatal(err)
	}
	viewPath := filepath.Join(p.Root, "action", "alpha.md")
	if runtime.GOOS != "windows" {
		if err := os.MkdirAll(filepath.Dir(viewPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", ".inbox", "tasks", "alpha", "receipt.md"), viewPath); err != nil {
			t.Fatal(err)
		}
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	assertHardlinkToReceipt(t, viewPath, receipt)

	// In-place edit on the hard-linked view is immediately visible in canonical receipt.
	edited := Receipt("needs-you", "en", "Initial") + "user reply\n"
	if err := os.WriteFile(viewPath, []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(receipt)
	if err != nil || string(got) != edited {
		t.Fatalf("canonical receipt did not see in-place hardlink edit: %q err=%v", got, err)
	}

	// WriteReceipt atomically replaces receipt.md and relinks action/alpha.md to the new inode.
	updated := Receipt("needs-you", "en", "Round 2")
	if err := WriteReceipt(receipt, []byte(updated), 0644); err != nil {
		t.Fatal(err)
	}
	assertHardlinkToReceipt(t, viewPath, receipt)
	if viewData, err := os.ReadFile(viewPath); err != nil || string(viewData) != updated {
		t.Fatalf("hardlink view did not update after WriteReceipt: %q err=%v", viewData, err)
	}
}

func TestWorkViewRelocatesHardlinkInPlaceAcrossBuckets(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(p.Task("pending-move"), "receipt.md")
	if err := WriteReceipt(receipt, []byte(Receipt("running", "en", "Working")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	doingPending := filepath.Join(p.Root, "doing", "pending-move.md")
	assertHardlinkToReceipt(t, doingPending, receipt)

	// Background naming renames doing/pending-move.md -> doing/ship-feature.md.
	if err := WriteMeta(p.Task("pending-move"), Meta{Title: "ship-feature", Project: "inbox"}); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(doingPending); !os.IsNotExist(err) {
		t.Fatalf("old pending view remained: %v", err)
	}
	doingNamed := filepath.Join(p.Root, "doing", "ship-feature.md")
	assertHardlinkToReceipt(t, doingNamed, receipt)

	// Status transition running -> review updates receipt and relocates doing/ -> done/.
	if err := WriteReceipt(receipt, []byte(Receipt("review", "en", "Finished")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(doingNamed); !os.IsNotExist(err) {
		t.Fatalf("old doing view remained: %v", err)
	}
	doneNamed := filepath.Join(p.Root, "done", "ship-feature.md")
	assertHardlinkToReceipt(t, doneNamed, receipt)
}
