package plugin

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestWorkspaceExternalPluginManifestLifecycleAndTool(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	pluginDir := filepath.Join(p.Root, "plugins", "release-notes")
	if err := os.MkdirAll(pluginDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "prompt.md"), []byte("Keep release notes concise."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "weekly.md"), []byte("---\nschedule: \"0 18 * * 5\"\nplugin: release-notes\n---\nDraft notes.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	toolName := "check.sh"
	toolBody := "#!/bin/sh\necho \"workspace=$INBOX_WORKSPACE arg=$1\"\n"
	if runtime.GOOS == "windows" {
		toolName = "check.bat"
		toolBody = "@echo workspace=%INBOX_WORKSPACE% arg=%1\r\n"
	}
	if err := os.WriteFile(filepath.Join(pluginDir, toolName), []byte(toolBody), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "id": "release-notes",
  "version": "1.0.0",
  "name": "Release Notes",
  "description": "Workspace-local release notes helper",
  "reads": ["tasks"],
  "writes": ["library/artifacts"],
  "prompt_file": "prompt.md",
  "schedules": ["weekly.md"],
  "tools": {"check": "` + toolName + `"},
  "actions": {"draft": {"title": "Draft release notes", "body": "Summarize: {{query}}"}}
}`
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}

	reg, err := LoadWorkspace(&Registry{}, p)
	if err != nil {
		t.Fatalf("LoadWorkspace: %v", err)
	}
	if err := reg.Set(p, "release-notes", settings.PluginConfig{Enabled: true, Maintenance: true}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	cfg, err = settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.PromptFragment(p, cfg); !strings.Contains(got, "Keep release notes concise.") {
		t.Fatalf("missing prompt fragment: %q", got)
	}
	if _, err := os.Stat(filepath.Join(p.Root, "settings", "schedules", "weekly.md")); err != nil {
		t.Fatalf("schedule template not installed: %v", err)
	}
	title, body, err := reg.RunAction(p, cfg, "release-notes", "draft", "v0.2.0")
	if err != nil || title != "Draft release notes" || !strings.Contains(body, "v0.2.0") {
		t.Fatalf("unexpected action result: %q %q %v", title, body, err)
	}
	var out bytes.Buffer
	if err := reg.RunTool(p, cfg, "release-notes", []string{"check", "ok"}, &out); err != nil {
		t.Fatalf("RunTool: %v", err)
	}
	if !strings.Contains(out.String(), "workspace="+p.Root) || !strings.Contains(out.String(), "arg=ok") {
		t.Fatalf("unexpected tool output: %q", out.String())
	}
}

func TestWorkspaceExternalPluginRejectsPathEscape(t *testing.T) {
	p := workspace.New(t.TempDir())
	pluginDir := filepath.Join(p.Root, "plugins", "bad")
	if err := os.MkdirAll(pluginDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(`{"id":"bad","prompt_file":"../secret.md"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWorkspace(&Registry{}, p); err == nil {
		t.Fatal("expected path escape error")
	}
}
