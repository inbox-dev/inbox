//go:build !boxcompat

package runner

import (
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestPublicReceiptUsesPortableLinks(t *testing.T) {
	task := t.TempDir()
	input := workspace.Receipt("review", "en", "[proof](file:///tmp/proof.md)")
	got := sessionReceipt(input, task, settings.Defaults(), workspace.Meta{})
	for _, want := range []string{"[proof](file:///tmp/proof.md)", "[progress.log](.run/progress.log)", "[chat.md](.run/chat.md)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in receipt: %s", want, got)
		}
	}
	if strings.Contains(got, "vscode://") {
		t.Fatal("editor-specific link in public receipt", got)
	}

	wsTask := workspace.New(t.TempDir()).Task("demo-task")
	gotWS := sessionReceipt(input, wsTask, settings.Defaults(), workspace.Meta{})
	for _, want := range []string{"[progress.log](/.inbox/tasks/demo-task/.run/progress.log)", "[chat.md](/.inbox/tasks/demo-task/.run/chat.md)"} {
		if !strings.Contains(gotWS, want) {
			t.Fatalf("missing workspace-root-relative link %q in receipt: %s", want, gotWS)
		}
	}
	if strings.Contains(gotWS, "vscode://") {
		t.Fatal("editor-specific link in workspace receipt", gotWS)
	}
}
