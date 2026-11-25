package templates

import (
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
