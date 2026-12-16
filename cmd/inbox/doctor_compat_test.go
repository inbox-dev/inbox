package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestReportReleaseAlignment(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "a.txt")
	runGit(t, repo, "commit", "-m", "feat: initial")
	runGit(t, repo, "tag", "v0.1.0")

	var buf bytes.Buffer
	reportReleaseAlignment(repo, &buf)
	if got := buf.String(); !strings.Contains(got, "[ok] main matches latest release tag (v0.1.0)") {
		t.Fatalf("expected aligned release output, got %q", got)
	}

	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "b.txt")
	runGit(t, repo, "commit", "-m", "fix: next")

	buf.Reset()
	reportReleaseAlignment(repo, &buf)
	if got := buf.String(); !strings.Contains(got, "[info] pending release: main is 1 commit(s) ahead of latest release tag v0.1.0") {
		t.Fatalf("expected pending release info, got %q", got)
	}
}
