package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestModelsCLIReplaceAndCheck(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(t.TempDir(), "fake-agy.sh")
	script := "#!/bin/sh\nif [ \"$1\" = \"models\" ]; then\necho \"model-next-low Next (Low)\"\necho \"model-main-medium Main (Medium)\"\nexit 0\nfi\nexit 1\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: fakeBin, Model: "model-main", ReasoningEffort: "medium"}
	cfg.Classifier.Model = "model-stale"
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	var checkOut bytes.Buffer
	if err := run([]string{"--workspace", root, "models", "check"}, strings.NewReader(""), &checkOut, &checkOut); err != nil {
		t.Fatalf("models check failed: %v\n%s", err, checkOut.String())
	}
	if !strings.Contains(checkOut.String(), `invalid configured model "model-stale"`) {
		t.Fatalf("expected invalid model warning, got:\n%s", checkOut.String())
	}

	var repOut bytes.Buffer
	if err := run([]string{"--workspace", root, "models", "replace", "model-stale", "model-next"}, strings.NewReader(""), &repOut, &repOut); err != nil {
		t.Fatalf("models replace failed: %v\n%s", err, repOut.String())
	}
	if !strings.Contains(repOut.String(), "settings/config.json (1)") {
		t.Fatalf("unexpected replace output:\n%s", repOut.String())
	}

	checkOut.Reset()
	if err := run([]string{"--workspace", root, "models", "check"}, strings.NewReader(""), &checkOut, &checkOut); err != nil {
		t.Fatalf("second models check failed: %v\n%s", err, checkOut.String())
	}
	if strings.Contains(checkOut.String(), "WARN invalid") {
		t.Fatalf("expected clean models check after replace, got:\n%s", checkOut.String())
	}
}
