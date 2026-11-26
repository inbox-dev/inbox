package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStatusViewsFollowStableReceipts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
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
	canonicalReceipt, err := filepath.EvalSymlinks(receipt)
	if err != nil {
		t.Fatal(err)
	}
	// Empty later/ should auto-hide so the workspace root stays uncluttered.
	if _, err := os.Lstat(filepath.Join(p.Root, "later")); !os.IsNotExist(err) {
		t.Fatalf("empty later/ should be auto-hidden, err=%v", err)
	}
	old := filepath.Join(p.Root, "action", "example.md")
	if target, err := filepath.EvalSymlinks(old); err != nil || target != canonicalReceipt {
		t.Fatalf("navigation did not open canonical receipt: %q, %v", target, err)
	}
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
	if target, err := filepath.EvalSymlinks(old); err != nil || target != canonicalReceipt {
		t.Fatalf("named view changed the task path: %q, %v", target, err)
	}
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
	if target, err := filepath.EvalSymlinks(newLink); err != nil || target != canonicalReceipt {
		t.Fatalf("done navigation did not open stable receipt: %q, %v", target, err)
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Fatal("canonical receipt moved or deleted", err)
	}
}

func TestProjectReviewViewArchiveAndReclassification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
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
	canonical, err := filepath.EvalSymlinks(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(archiveLink); err != nil || resolved != canonical {
		t.Fatalf("archive symlink missing or wrong target: %q err=%v", resolved, err)
	}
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

	// Reclassifying via receipt frontmatter moves the archive symlink cleanly.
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
	if resolved, err := filepath.EvalSymlinks(movedLink); err != nil || resolved != canonical {
		t.Fatalf("reclassified archive symlink missing: %q err=%v", resolved, err)
	}

	projects, err := ListProjects(p)
	if err != nil || len(projects) < 1 {
		t.Fatalf("ListProjects failed: %+v %v", projects, err)
	}
}

func TestPortableViewsConflictDoesNotBlockOtherTasks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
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
	if _, err := os.Lstat(filepath.Join(p.Root, "ongoing", "beta.md")); !os.IsNotExist(err) {
		t.Fatalf("stale ongoing/beta.md survived: %v", err)
	}
}

func TestNumberedViewStyleAndCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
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
	expected := filepath.Join(p.Root, "1-done", "fix-login.md")
	if got := ViewTarget(p, "numbered", "pending-abc", "review", meta); got != expected {
		t.Fatalf("ViewTarget = %q, want %q", got, expected)
	}
	for _, oldDir := range []string{"action", "done", "later", "ongoing"} {
		if _, err := os.Lstat(filepath.Join(p.Root, oldDir)); !os.IsNotExist(err) {
			t.Fatalf("inactive empty view dir %s should be cleaned up, err=%v", oldDir, err)
		}
	}
	for _, newDir := range []string{"0-action", "1-done", "3-ongoing"} {
		if info, err := os.Stat(filepath.Join(p.Root, newDir)); err != nil || !info.IsDir() {
			t.Fatalf("numbered view dir %s missing: %v", newDir, err)
		}
	}
}
