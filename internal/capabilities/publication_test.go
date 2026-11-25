package capabilities

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
)

func TestInheritedConfigurationDoesNotRewriteNativeState(t *testing.T) {
	p, cfg, home := fixture(t)
	if err := Sync(p, cfg, "codex"); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".codex", "config.toml")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	cfg.NativeConfigMode = "inherit"
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "gpt-5.4", ReasoningEffort: "medium"}
	if err := Sync(p, cfg, "codex"); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(config)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("inherited mode changed native config: %v", err)
	}
	if target, err := os.Readlink(filepath.Join(home, ".codex", "skills", "alpha")); err != nil || target == "" {
		t.Fatalf("inherited mode removed managed skill: %v", err)
	}
	if state, err := PublicationStatus(p, cfg, "codex"); err != nil || state.State != "inherited" {
		t.Fatalf("inherited mode reported stale publication: %+v %v", state, err)
	}
}

func TestPublicationTracksDefinitionEditsAndFailures(t *testing.T) {
	p, cfg, home := fixture(t)
	check := func(want string) {
		t.Helper()
		got, err := PublicationStatus(p, cfg, "codex")
		if err != nil || got.State != want {
			t.Fatalf("publication %s: %+v %v", want, got, err)
		}
	}
	check("pending")
	if err := Sync(p, cfg, "codex"); err != nil {
		t.Fatal(err)
	}
	check("published")
	skill := filepath.Join(p.Root, "settings", "skills", "alpha", "SKILL.md")
	if err := os.WriteFile(skill, []byte("changed guidance"), 0600); err != nil {
		t.Fatal(err)
	}
	check("pending")
	if err := Sync(p, cfg, "codex"); err != nil {
		t.Fatal(err)
	}
	check("published")
	registry := filepath.Join(p.Root, "settings", "mcp.json")
	if err := os.WriteFile(registry, []byte(`{"docs":{"url":"https://example.com/changed"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	check("pending")
	if err := Sync(p, cfg, "codex"); err != nil {
		t.Fatal(err)
	}
	check("published")
	owner := filepath.Join(home, ".codex", ".inbox-owner.json")
	if err := os.WriteFile(owner, []byte(`{"workspace":"/other-inbox"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(p, cfg, "codex"); err == nil {
		t.Fatal("conflicting owner accepted")
	}
	check("failed")
	raw, err := os.ReadFile(publicationFile(p, "codex"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "https://") || strings.Contains(string(raw), "other-inbox") || strings.Contains(string(raw), "changed guidance") {
		t.Fatalf("publication status retained private definition: %s", raw)
	}
	// A broken selected definition remains a visible failed attempt; fixing it
	// changes the fingerprint and makes the status pending for the next start.
	if err := os.Remove(skill); err != nil {
		t.Fatal(err)
	}
	if err := Sync(p, cfg, "codex"); err == nil {
		t.Fatal("missing skill accepted")
	}
	check("failed")
	if err := os.WriteFile(skill, []byte("restored guidance"), 0600); err != nil {
		t.Fatal(err)
	}
	check("pending")
}

func TestDefaultsInheritNativeConfiguration(t *testing.T) {
	p, _, home := fixture(t)
	cfg := settings.Defaults()
	if cfg.NativeConfigMode != "inherit" {
		t.Fatalf("Defaults().NativeConfigMode = %q, want inherit", cfg.NativeConfigMode)
	}
	e := cfg.Engines["codex"]
	e.Skills = []string{"alpha"}
	e.MCP = []string{"docs"}
	cfg.Engines["codex"] = e
	if err := Sync(p, cfg, "codex"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("default inherited mode created native config: %v", err)
	}
	if state, err := PublicationStatus(p, cfg, "codex"); err != nil || state.State != "inherited" {
		t.Fatalf("default inherited publication = %+v %v", state, err)
	}
}
