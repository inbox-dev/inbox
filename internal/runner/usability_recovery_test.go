package runner

import (
	"context"
	"encoding/json"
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
	entries, err := os.ReadDir(filepath.Join(p.Root, "tasks"))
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
func TestProgressSummaryShowsUpdatesWithoutCommandArguments(t *testing.T) {
	var event map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"item":{"type":"agent_message","text":"正在核验模板恢复"}}`), &event)
	if got := progressSummary("item.completed", event); got != "" {
		t.Fatalf("ordinary answer copied into progress: %s", got)
	}
	_ = json.Unmarshal([]byte(`{"item":{"type":"agent_message","text":"[progress] 正在核验模板恢复"}}`), &event)
	if got := progressSummary("item.completed", event); !strings.Contains(got, "正在核验模板恢复") || strings.Contains(got, "[progress]") {
		t.Fatalf("stage update absent or still tagged: %s", got)
	}
	_ = json.Unmarshal([]byte(`{"item":{"type":"agent_message","text":"[progress] AWS_ACCESS_KEY_ID=AKIA1234567890123456"}}`), &event)
	if got := progressSummary("item.completed", event); strings.Contains(got, "AKIA") {
		t.Fatalf("AWS credential included in progress: %s", got)
	}
	_ = json.Unmarshal([]byte(`{"item":{"type":"agent_message","text":"[progress] glpat-exampletoken123456"}}`), &event)
	if got := progressSummary("item.completed", event); strings.Contains(got, "glpat-") {
		t.Fatalf("GitLab token included in progress: %s", got)
	}
	_ = json.Unmarshal([]byte(`{"item":{"type":"agent_message","text":"[progress] eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJl"}}`), &event)
	if got := progressSummary("item.completed", event); strings.Contains(got, "eyJ") {
		t.Fatalf("JWT included in progress: %s", got)
	}
	_ = json.Unmarshal([]byte(`{"item":{"type":"agent_message","text":"[progress] 12345678901234567890123456789012"}}`), &event)
	if got := progressSummary("item.completed", event); strings.Contains(got, "12345678901234567890123456789012") {
		t.Fatalf("long token included in progress: %s", got)
	}
	_ = json.Unmarshal([]byte(`{"item":{"type":"agent_message","text":"[progress] api_key=hidden"}}`), &event)
	if got := progressSummary("item.completed", event); strings.Contains(got, "hidden") {
		t.Fatalf("sensitive update included in progress: %s", got)
	}
	_ = json.Unmarshal([]byte(`{"item":{"type":"command_execution","command":"secret-token-should-not-appear","status":"completed"}}`), &event)
	got := progressSummary("item.completed", event)
	if !strings.Contains(got, "Check · 完成 / completed") || strings.Contains(got, "secret-token") {
		t.Fatalf("unsafe or absent tool state: %s", got)
	}
	_ = json.Unmarshal([]byte(`{"item":{"type":"reasoning","text":"private reasoning"}}`), &event)
	if got := progressSummary("item.completed", event); got != "" {
		t.Fatalf("reasoning exposed: %s", got)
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
