package runner

import (
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestSessionReceiptRendersStateAwareCommandsWithoutDuplication(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	task := p.Task("cmd-demo")
	meta := workspace.Meta{Engine: "codex", Model: "gpt-5.4"}

	cases := []struct {
		status  string
		lang    string
		engine  string
		heading string
		header  string
		want    []string
		absent  []string
	}{
		{"running", "en", "codex", "## Commands", "| Command (write under `## Command` or `## Reply` and save) | Action |", []string{"`stop`", "`next: <text>`", "`/swarm`", "`/plan`", "`/compact`", "## Command", "## Reply"}, []string{"`/goal`"}},
		{"review", "en", "agy", "## Commands", "| Command (write under `## Command` or `## Reply` and save) | Action |", []string{"`/goal`", "`/swarm`", "`/plan`", "`/compact`", "`later`", "`close`", "## Command", "## Reply"}, nil},
		{"later", "zh", "agy", "## 可用命令", "| 命令（填入 `## 命令` 或 `## 回复` 并保存） | 说明 |", []string{"`/goal`", "`now`", "`close`", "## 命令", "## 回复"}, nil},
		{"closed", "zh", "agy", "## 可用命令", "| 命令（填入 `## 命令` 或 `## 回复` 并保存） | 说明 |", []string{"| `restore` |", "## 命令", "## 回复"}, []string{"`/goal`", "`/swarm`"}},
	}

	for _, tc := range cases {
		cfg := settings.Defaults()
		cfg.Language = tc.lang
		m := meta
		m.Engine = tc.engine
		doc := "---\nstatus: " + tc.status + "\n---\n## Summary\n\nBody.\n\n## Reply\n"
		rendered := sessionReceipt(doc, task, cfg, m)
		if !strings.Contains(rendered, tc.heading) {
			t.Fatalf("status=%s lang=%s missing heading %q in:\n%s", tc.status, tc.lang, tc.heading, rendered)
		}
		if !strings.Contains(rendered, tc.header) {
			t.Fatalf("status=%s lang=%s missing table header %q in:\n%s", tc.status, tc.lang, tc.header, rendered)
		}
		for _, sub := range tc.want {
			if !strings.Contains(rendered, sub) {
				t.Fatalf("status=%s lang=%s missing %q in:\n%s", tc.status, tc.lang, sub, rendered)
			}
		}
		for _, sub := range tc.absent {
			if strings.Contains(rendered, sub) {
				t.Fatalf("status=%s lang=%s unexpectedly contained %q in:\n%s", tc.status, tc.lang, sub, rendered)
			}
		}
		// Refreshing twice must not duplicate the Commands section or Command form section.
		again := sessionReceipt(rendered, task, cfg, m)
		if strings.Count(again, tc.header) != 1 {
			t.Fatalf("status=%s lang=%s duplicated %q in:\n%s", tc.status, tc.lang, tc.header, again)
		}
	}

	// User-authored ## Commands section must survive StripSessionSection.
	userDoc := "## Summary\n\nIntro.\n\n## Commands\n\nRun `make build`.\n\n## Reply\n"
	stripped := workspace.StripSessionSection(userDoc)
	if !strings.Contains(stripped, "Run `make build`.") {
		t.Fatalf("user-authored Commands section was stripped:\n%s", stripped)
	}
}

func TestComposeFormIntakeAndCommandNormalization(t *testing.T) {
	raw := "\n<!-- comment -->\n\n## 可用命令\n\n| 命令（填入 `## 命令`，可留空） | 说明 |\n|---|---|\n| `/goal` | 彻底完成目标 |\n\n## 命令\n\ngoal\n\n## 任务\n\n完成模块重构\n"
	body, titleSource := extractIntakeBody(raw, true)
	if body != "/goal 完成模块重构" {
		t.Fatalf("extractIntakeBody body = %q, want %q", body, "/goal 完成模块重构")
	}
	if titleSource != "完成模块重构" {
		t.Fatalf("extractIntakeBody titleSource = %q, want %q", titleSource, "完成模块重构")
	}

	empty := "\n<!-- comment -->\n\n## 可用命令\n\n| 命令（填入 `## 命令`，可留空） | 说明 |\n|---|---|\n| `/goal` | 彻底完成目标 |\n\n## 命令\n\n## 任务\n\n> 2026-12-21 09:00 已收到 [old](.inbox/tasks/old/receipt.md)\n"
	if !isEmptyComposeBody(empty) {
		t.Fatalf("expected empty compose form with accepted notice to be treated as empty")
	}
	if b, _ := extractIntakeBody(empty, true); strings.TrimSpace(b) != "" {
		t.Fatalf("empty compose form should produce empty intake body, got %q", b)
	}
}
