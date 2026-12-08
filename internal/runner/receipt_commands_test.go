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
		want   []string
	}{
		{"running", "en", []string{"## Commands", "`next: <text>`", "`stop`"}},
		{"review", "en", []string{"## Commands", "`later`", "`close`"}},
		{"later", "zh", []string{"## 可用命令", "`now`", "`close`"}},
		{"closed", "zh", []string{"## 可用命令", "`restore`"}},
	}

	for _, tc := range cases {
		cfg := settings.Defaults()
		cfg.Language = tc.lang
		doc := "---\nstatus: " + tc.status + "\n---\n## Summary\n\nBody.\n\n## Reply\n"
		rendered := sessionReceipt(doc, task, cfg, meta)
		for _, sub := range tc.want {
			if !strings.Contains(rendered, sub) {
				t.Fatalf("status=%s lang=%s missing %q in:\n%s", tc.status, tc.lang, sub, rendered)
			}
		}
		// Refreshing twice must not duplicate the Commands section.
		again := sessionReceipt(rendered, task, cfg, meta)
		if strings.Count(again, tc.want[0]) != 1 {
			t.Fatalf("status=%s lang=%s duplicated %q in:\n%s", tc.status, tc.lang, tc.want[0], again)
		}
	}

	// User-authored ## Commands section must survive StripSessionSection.
	userDoc := "## Summary\n\nIntro.\n\n## Commands\n\nRun `make build`.\n\n## Reply\n"
	stripped := workspace.StripSessionSection(userDoc)
	if !strings.Contains(stripped, "Run `make build`.") {
		t.Fatalf("user-authored Commands section was stripped:\n%s", stripped)
	}
}
