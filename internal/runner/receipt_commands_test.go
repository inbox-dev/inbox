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
		status string
		lang   string
		header string
		want   []string
	}{
		{"running", "en", "| Command (write under `## Reply` and save) | Action |", []string{"| `next: <text>` |", "| `stop` |"}},
		{"review", "en", "| Command (write under `## Reply` and save) | Action |", []string{"| `later` |", "| `close` |"}},
		{"later", "zh", "| 可用命令（写入 `## 回复` 并保存） | 说明 |", []string{"| `now` |", "| `close` |"}},
		{"closed", "zh", "| 可用命令（写入 `## 回复` 并保存） | 说明 |", []string{"| `restore` |"}},
	}

	for _, tc := range cases {
		cfg := settings.Defaults()
		cfg.Language = tc.lang
		doc := "---\nstatus: " + tc.status + "\n---\n## Summary\n\nBody.\n\n## Reply\n"
		rendered := sessionReceipt(doc, task, cfg, meta)
		if !strings.Contains(rendered, tc.header) {
			t.Fatalf("status=%s lang=%s missing table header %q in:\n%s", tc.status, tc.lang, tc.header, rendered)
		}
		for _, sub := range tc.want {
			if !strings.Contains(rendered, sub) {
				t.Fatalf("status=%s lang=%s missing %q in:\n%s", tc.status, tc.lang, sub, rendered)
			}
		}
		// Refreshing twice must not duplicate the Commands table.
		again := sessionReceipt(rendered, task, cfg, meta)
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
