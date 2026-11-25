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
}
