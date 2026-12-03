package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
)

func TestComposeRestoredAfterEachSubmission(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AutoClassify = false
	cfg.QuietSeconds = 1
	s := instance(p)
	source := filepath.Join(p.Root, "new.md")
	for _, body := range []string{"first request", "second request"} {
		if err := os.WriteFile(source, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-3 * time.Second)
		if err := os.Chtimes(source, past, past); err != nil {
			t.Fatal(err)
		}
		if err := s.intakeSource(context.Background(), cfg, source, true); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(got), string(templates.ComposeForConfig(cfg))) || !strings.Contains(string(got), body) || !strings.Contains(string(got), "receipt.md)") {
			t.Fatalf("template or accepted notice not restored: %q", got)
		}
		if err := s.intakeSource(context.Background(), cfg, source, true); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(p.TasksDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("template produced a phantom task: %d", len(entries))
	}
}
func TestClassificationEmptyProjectUsesDefault(t *testing.T) {
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"demo": "/tmp"}
	cfg.DefaultProject = "demo"
	got, err := parseClassification([]byte(`{"slug":"say-hello","project":""}`), cfg, true, true)
	if err != nil || got.Project != "demo" {
		t.Fatalf("default not used: %+v %v", got, err)
	}
	if _, err := parseClassification([]byte(`{"slug":"say-hello","project":"unknown"}`), cfg, true, true); err == nil {
		t.Fatal("unknown project accepted")
	}
}
func TestRedactSecretsMasksCredentialsWhileKeepingIdentifiers(t *testing.T) {
	cases := []struct {
		input string
		hide  string
	}{
		{"AWS_ACCESS_KEY_ID=AKIA1234567890123456", "AKIA1234567890123456"},
		{"token glpat-exampletoken123456", "glpat-exampletoken123456"},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJl", "eyJhbGciOiJIUzI1NiJ9"},
		{"api_key=supersecretvalue", "supersecretvalue"},
		{"Authorization: Bearer bearer_secret_token_99", "bearer_secret_token_99"},
	}
	for _, tc := range cases {
		got := redactSecrets(tc.input)
		if strings.Contains(got, tc.hide) {
			t.Fatalf("credential leaked from redactSecrets(%q): %q", tc.input, got)
		}
	}
	plain := "commit 1234567890abcdef1234567890abcdef12345678 uuid 550e8400-e29b-41d4-a716-446655440000"
	if got := redactSecrets(plain); got != plain {
		t.Fatalf("non-secret identifiers altered: %q", got)
	}
}

func TestInheritedNativeConfigDispatchesWithoutPublishingCapabilities(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.NativeConfigMode = "inherit"
	engine := cfg.Engines["codex"]
	engine.Skills = []string{"missing-test-skill"}
	cfg.Engines["codex"] = engine
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "new.md"), []byte("---\nproject: demo\n---\nCheck inherited setup\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Task("check-inherited-setup")); err != nil {
		t.Fatalf("inherited native setup did not dispatch: %v", err)
	}
}
