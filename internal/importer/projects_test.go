package importer

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDiscoverProjectsFromCodexAndEditorAndNoiseFilter(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "inbox")
	repoA := filepath.Join(home, "pro", "alpha-service")
	repoB := filepath.Join(home, "pro", "beta-web")
	noisyWorktree := filepath.Join(home, ".codex", "worktrees", "abc", "alpha-service")
	noisyCodexDoc := filepath.Join(home, "Documents", "Codex", "2026-04-20-tmp")
	for _, dir := range []string{ws, repoA, repoB, noisyWorktree, noisyCodexDoc} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repoA, "AGENTS.md"), []byte("# Rules\n"), 0644); err != nil {
		t.Fatal(err)
	}

	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0755); err != nil {
		t.Fatal(err)
	}
	stateJSON := `{"electron-saved-workspace-roots":[` +
		`"` + filepath.ToSlash(repoA) + `",` +
		`"` + filepath.ToSlash(ws) + `",` +
		`"` + filepath.ToSlash(home) + `"]}`
	if err := os.WriteFile(filepath.Join(codexDir, ".codex-global-state.json"), []byte(stateJSON), 0644); err != nil {
		t.Fatal(err)
	}
	toml := "[projects.\"" + filepath.ToSlash(noisyWorktree) + "\"]\ntrust_level = \"trusted\"\n" +
		"[projects.\"" + filepath.ToSlash(noisyCodexDoc) + "\"]\ntrust_level = \"trusted\"\n"
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(toml), 0644); err != nil {
		t.Fatal(err)
	}

	// Add repoB via VS Code storage.json.
	vscodeStorage := editorStoragePath(home, "Code")
	if err := os.MkdirAll(filepath.Dir(vscodeStorage), 0755); err != nil {
		t.Fatal(err)
	}
	uri := "file://" + filepath.ToSlash(repoB)
	if runtime.GOOS == "windows" {
		uri = "file:///" + filepath.ToSlash(repoB)
	}
	if err := os.WriteFile(vscodeStorage, []byte(`{"openedPathsList":{"entries":[{"folderUri":"`+uri+`"}]}}`), 0644); err != nil {
		t.Fatal(err)
	}

	got := DiscoverProjects(DiscoverOptions{
		HomeDir:       home,
		WorkspaceRoot: ws,
		Source:        "auto",
	})
	if len(got) != 2 {
		t.Fatalf("expected 2 filtered projects, got %+v", got)
	}
	// repoA has AGENTS.md so it sorts first.
	if got[0].Name != "alpha-service" || !got[0].HasAgentsMD || got[0].Source != "codex" {
		t.Fatalf("unexpected first candidate: %+v", got[0])
	}
	if got[1].Name != "beta-web" || got[1].HasAgentsMD || got[1].Source != "vscode" {
		t.Fatalf("unexpected second candidate: %+v", got[1])
	}
}

func TestDiscoverProjectsScanGitReposAndDedupeExisting(t *testing.T) {
	root := t.TempDir()
	repo1 := filepath.Join(root, "repo-one")
	repo2 := filepath.Join(root, "group", "repo-two")
	for _, dir := range []string{filepath.Join(repo1, ".git"), filepath.Join(repo2, ".git")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	got := DiscoverProjects(DiscoverOptions{
		ScanDir:  root,
		Existing: map[string]string{"repo-one": repo1},
	})
	if len(got) != 1 || got[0].Name != "repo-two" || got[0].Source != "git" {
		t.Fatalf("expected only repo-two, got %+v", got)
	}
}
