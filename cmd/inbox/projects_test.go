package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestProjectsAddListRemoveAndImport(t *testing.T) {
	ws := t.TempDir()
	p := workspace.New(ws)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	repoDir := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "AGENTS.md"), []byte("# rules\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := projectsCommand(p, []string{"add", repoDir}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("projects add: %v", err)
	}
	if !strings.Contains(out.String(), "my-app") {
		t.Fatalf("unexpected add output: %s", out.String())
	}

	out.Reset()
	if err := projectsCommand(p, nil, strings.NewReader(""), &out); err != nil {
		t.Fatalf("projects list: %v", err)
	}
	if !strings.Contains(out.String(), "my-app") || !strings.Contains(out.String(), "yes") {
		t.Fatalf("expected AGENTS.md status in list output: %s", out.String())
	}

	// Scan import from a folder containing another git repo.
	scanRoot := t.TempDir()
	secondRepo := filepath.Join(scanRoot, "billing-api")
	if err := os.MkdirAll(filepath.Join(secondRepo, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := projectsCommand(p, []string{"import", "--yes", scanRoot}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("projects import: %v", err)
	}
	loaded, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Projects["billing-api"] == "" {
		t.Fatalf("billing-api was not imported: %+v", loaded.Projects)
	}

	out.Reset()
	if err := projectsCommand(p, []string{"rm", "my-app"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("projects rm: %v", err)
	}
	loaded, _ = settings.Load(p)
	if _, exists := loaded.Projects["my-app"]; exists {
		t.Fatalf("my-app was not removed: %+v", loaded.Projects)
	}
}
