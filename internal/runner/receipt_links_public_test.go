//go:build !boxcompat

package runner

import (
	"path/filepath"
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
	wantProgress := workspace.FileLink(filepath.Join(wsTask, ".run", "progress.log"))
	wantChat := workspace.FileLink(filepath.Join(wsTask, ".run", "chat.md"))
	for _, want := range []string{wantProgress, wantChat} {
		if !strings.Contains(want, "](file:///") {
			t.Fatalf("expected file:/// URI in %q", want)
		}
		if !strings.Contains(gotWS, want) {
			t.Fatalf("missing file URI link %q in receipt: %s", want, gotWS)
		}
	}
	if strings.Contains(gotWS, "vscode://") {
		t.Fatal("editor-specific link in workspace receipt", gotWS)
	}
}
