package runner

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNamingTextExpandsOnlyOwnedPastedProse(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "scratch")
	os.Mkdir(dir, 0700)
	path := filepath.Join(dir, "pasted-text-1234.txt")
	os.WriteFile(path, []byte("请审查JAI的邮件路由"), 0600)
	os.Mkdir(filepath.Join(root, "attachments"), 0700)
	obsidian := filepath.Join(root, "attachments", "12345678-1234-1234-1234-123456789012-pasted-text.txt")
	os.WriteFile(obsidian, []byte("Obsidian long task body"), 0600)
	if got := namingText(filepath.Join(root, "request.md"), "[request](attachments/"+filepath.Base(obsidian)+")"); !strings.Contains(got, "Obsidian long task body") {
		t.Fatal(got)
	}
	outside := filepath.Join(t.TempDir(), "pasted-text-secret.txt")
	os.WriteFile(outside, []byte("PRIVATE"), 0600)
	os.Symlink(outside, filepath.Join(dir, "pasted-text-link.txt"))
	symlinkOwner := t.TempDir()
	os.Symlink(filepath.Dir(outside), filepath.Join(symlinkOwner, "attachments"))
	if got := namingText(filepath.Join(symlinkOwner, "request.md"), "[request](attachments/pasted-text-secret.txt)"); strings.Contains(got, "PRIVATE") {
		t.Fatal(got)
	}
	link := func(p string) string { return "[request](vscode://file" + (&url.URL{Path: p}).EscapedPath() + ")" }
	raw := link(path) + link(outside) + link(filepath.Join(dir, "pasted-text-link.txt"))
	got := namingText(filepath.Join(root, "request.md"), raw)
	if !strings.Contains(got, "请审查JAI") || strings.Contains(got, "PRIVATE") {
		t.Fatal(got)
	}
	os.WriteFile(path, []byte(strings.Repeat("x", 5000)), 0600)
	got = namingText(filepath.Join(root, "request.md"), link(path)+link(path))
	if strings.Count(got, "x") != 4000 {
		t.Fatalf("expected bounded deduplicated contents, got %d", strings.Count(got, "x"))
	}
}
