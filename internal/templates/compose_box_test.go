package templates

import (
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestComposeBoxListsConfiguredProjectsAndModelDefaultsWithoutGoal(t *testing.T) {
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.AutoClassify = true
	cfg.DefaultExecutor = "agy"
	cfg.Projects = map[string]string{"varden": "/tmp/varden", "box": "/tmp/box"}
	cfg.Engines = map[string]settings.Engine{
		"agy":   {Command: "agy", Model: "sample-model", ReasoningEffort: "high"},
		"codex": {Command: "codex", Model: "other-model", ReasoningEffort: "medium"},
	}
	got := ComposeBox(cfg)
	fields, body := workspace.ReadDocument(string(got))
	if _, hasGoal := fields["goal"]; hasGoal {
		t.Fatalf("Box compose should not include goal field: %q", got)
	}
	if len(fields) != 4 || fields["project"] != "auto" || fields["engine"] != "agy" || fields["model"] != "sample-model" || fields["effort"] != "high" {
		t.Fatalf("Box compose frontmatter mismatch: %+v (%q)", fields, got)
	}
	if !strings.Contains(body, "box、varden") || !strings.Contains(body, "agy、codex") || !strings.Contains(body, "attach/") || strings.Contains(body, "goal") {
		t.Fatalf("Box compose omitted project/engine/attachment guidance or retained goal: %q", got)
	}
	if !strings.HasPrefix(strings.TrimSpace(body), "<!--") || !strings.HasSuffix(strings.TrimSpace(body), "-->") {
		t.Fatalf("guidance would be dispatched as a task: %q", body)
	}
}
