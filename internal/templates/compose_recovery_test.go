package templates

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestComposeMatchesFreshInputAndHasNoTaskBody(t *testing.T) {
	for _, language := range []string{"zh", "en"} {
		p := workspace.New(t.TempDir())
		if err := p.Ensure(); err != nil {
			t.Fatal(err)
		}
		if err := Install(p, language); err != nil {
			t.Fatal(err)
		}
		fresh, err := os.ReadFile(filepath.Join(p.Root, "new.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(fresh, Compose(language)) {
			t.Fatalf("%s: setup template differs from reset template", language)
		}
		fields, body := workspace.ReadDocument(string(fresh))
		if _, hasGoal := fields["goal"]; hasGoal {
			t.Fatalf("%s: goal field must be removed", language)
		}
		if fields["project"] != "auto" || fields["engine"] != "codex" || fields["model"] != "" || fields["effort"] != "" {
			t.Fatalf("%s: unexpected default fields: %v", language, fields)
		}
		if len(fields) != 4 {
			t.Fatalf("%s: unexpected fields: %v", language, fields)
		}
		if !strings.HasPrefix(strings.TrimSpace(body), "<!--") || !strings.HasSuffix(strings.TrimSpace(body), "-->") {
			t.Fatalf("%s: instruction must stay a non-dispatched comment: %q", language, body)
		}
	}
}
