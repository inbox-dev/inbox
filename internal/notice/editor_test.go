package notice

import (
	"strings"
	"testing"
)

func TestEditorOpen(t *testing.T) {
	target := "/tmp/a b's/receipt.md"
	for _, tc := range []struct{ editor, flag, fragment string }{
		{"auto", "-open", "file:///tmp/a%20b%27s/receipt.md"},
		{"vscode", "-open", "vscode://file/tmp/a%20b%27s/receipt.md"},
		{"cursor", "-open", "cursor://file/tmp/a%20b%27s/receipt.md"},
		{"obsidian", "-open", "obsidian://open?path="},
		{"terminal", "-execute", "open -a 'Terminal'"},
		{"My Editor", "-execute", "open -a 'My Editor'"},
	} {
		flag, value := editorOpen(tc.editor, target)
		if flag != tc.flag || !strings.Contains(value, tc.fragment) {
			t.Errorf("%q returned %q %q", tc.editor, flag, value)
		}
	}
}
