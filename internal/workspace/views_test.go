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
	old := filepath.Join(p.Root, "needs-you", "example.md")
	if target, err := filepath.EvalSymlinks(old); err != nil || target != canonicalReceipt {
		t.Fatalf("navigation did not open canonical receipt: %q, %v", target, err)
	}
	if err := WriteMeta(p.Task("example"), Meta{Title: "review-design"}); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatalf("provisional display link remained: %v", err)
	}
	old = filepath.Join(p.Root, "needs-you", "review-design.md")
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
	conflict := filepath.Join(p.Root, "needs-you", "alpha.md")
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
	if _, err := os.Stat(filepath.Join(p.Root, "needs-you", "beta.md")); err != nil {
		t.Fatalf("beta.md was blocked by alpha conflict: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(p.Root, "running", "beta.md")); !os.IsNotExist(err) {
		t.Fatalf("stale running/beta.md survived: %v", err)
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
	if err := SyncViews(p, "plain"); err != nil {
		t.Fatal(err)
	}
	if err := SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(p.Root, "3-done", "fix-login.md")
	if got := ViewTarget(p, "numbered", "pending-abc", "review", meta); got != expected {
		t.Fatalf("ViewTarget = %q, want %q", got, expected)
	}
	for _, oldDir := range []string{"errors", "needs-you", "later", "running", "done"} {
		if _, err := os.Lstat(filepath.Join(p.Root, oldDir)); !os.IsNotExist(err) {
			t.Fatalf("inactive empty view dir %s should be cleaned up, err=%v", oldDir, err)
		}
	}
	for _, newDir := range []string{"0-error", "0-needs-you", "1-later", "2-running", "3-done"} {
		if info, err := os.Stat(filepath.Join(p.Root, newDir)); err != nil || !info.IsDir() {
			t.Fatalf("numbered view dir %s missing: %v", newDir, err)
		}
	}
}
