package notice

import (
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
)

func TestPublicNotificationStaysEditorAgnostic(t *testing.T) {
	cfg := settings.Defaults()
	flag, target := editorOpen(cfg.Editor, "/workspace/tasks/task/receipt.md")
	if flag != "-open" || target != "file:///workspace/tasks/task/receipt.md" {
		t.Fatalf("default notification must use file URI, got %s %s", flag, target)
	}
}
