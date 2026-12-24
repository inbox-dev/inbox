package templates

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestInstallCreatesSingleInputAndUpgradesOnlyStockContract(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := Install(p, "en"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Root, "new.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Root, "compose.md")); !os.IsNotExist(err) {
		t.Fatalf("unexpected legacy input: %v", err)
	}
	for _, extra := range []string{"contract.en.md", "contract.zh.md"} {
		if _, err := os.Stat(filepath.Join(p.Root, "settings", extra)); !os.IsNotExist(err) {
			t.Fatalf("unexpected duplicate contract %s: %v", extra, err)
		}
	}
	contract := filepath.Join(p.Root, "settings", "contract.md")
	legacy, err := os.ReadFile(filepath.Join("testdata", "contract.en.legacy.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !legacyContract(legacy) {
		t.Fatal("legacy contract fixture does not match the original stock hash")
	}
	if err := os.WriteFile(contract, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(p, "en"); err != nil {
		t.Fatal(err)
	}
	upgraded, _ := os.ReadFile(contract)
	if strings.Contains(string(upgraded), "library/knowledge/") {
		t.Fatal("legacy unconditional Knowledge instruction survived")
	}
	custom := []byte("custom contract\n")
	if err := os.WriteFile(contract, custom, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(p, "en"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(contract)
	if string(got) != string(custom) {
		t.Fatal("custom contract was overwritten")
	}
}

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
		if fields["project"] != "" || fields["engine"] != "codex" || fields["model"] != "" || fields["effort"] != "" || fields["command"] != "" {
			t.Fatalf("%s: unexpected default fields: %v", language, fields)
		}
		if len(fields) != 5 {
			t.Fatalf("%s: unexpected fields: %v", language, fields)
		}
		if strings.Contains(body, "## 命令\n") || strings.Contains(body, "## Command\n") {
			t.Fatalf("%s: compose template should not contain separate Command heading:\n%s", language, body)
		}
		if cmd, tsk, isForm := workspace.ParseComposeForm(body); !isForm || cmd != "" || tsk != "" {
			t.Fatalf("%s: fresh compose form must be empty: isForm=%v cmd=%q tsk=%q\n%s", language, isForm, cmd, tsk, body)
		}
		if strings.Contains(body, "| `goal` |") || strings.Contains(body, "`/goal`") {
			t.Fatalf("%s: default codex compose template should hide goal:\n%s", language, body)
		}
		if !strings.Contains(body, "| `swarm` |") || !strings.Contains(body, "| `plan` |") || !strings.Contains(body, "| `pin` |") || !strings.Contains(body, "| `idea` |") || strings.Contains(body, "`/swarm`") || strings.Contains(body, "`/plan`") {
			t.Fatalf("%s: compose template missing bare command names:\n%s", language, body)
		}
		if !strings.Contains(body, "|---|---|") || strings.Contains(body, "<details>") || strings.Contains(body, "<table>") {
			t.Fatalf("%s: compose template should render a plain Markdown table without <details> or HTML:\n%s", language, body)
		}
	}
}

func TestInstallWritesDefaultSoundsWithoutOverwritingCustom(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := Install(p, "en"); err != nil {
		t.Fatal(err)
	}
	expected := []string{
		"closed.wav",
		"error.wav",
		"later.wav",
		"needs-you.wav",
		"review.wav",
		"started.wav",
		"your-todo.wav",
	}
	for _, name := range expected {
		data, err := os.ReadFile(filepath.Join(p.Root, "settings", "sounds", name))
		if err != nil {
			t.Fatalf("missing default sound %s: %v", name, err)
		}
		if len(data) < 44 || string(data[:4]) != "RIFF" {
			t.Fatalf("invalid wav header for %s", name)
		}
	}
	customPath := filepath.Join(p.Root, "settings", "sounds", "needs-you.wav")
	customBytes := []byte("custom-sound")
	if err := os.WriteFile(customPath, customBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(p, "en"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(customPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, customBytes) {
		t.Fatal("custom sound file was overwritten")
	}
}
