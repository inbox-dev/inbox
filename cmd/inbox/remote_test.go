package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/remote"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestRemoteCLILifecycle(t *testing.T) {
	ws := t.TempDir()
	remoteDir := filepath.Join(t.TempDir(), "InboxRemote")
	p := workspace.New(ws)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := run([]string{"--workspace", ws, "remote", "init", "--dir", remoteDir, "--mode", "checkbox", "--no-test"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatalf("remote init failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Remote sync enabled:") {
		t.Fatalf("unexpected remote init output:\n%s", out.String())
	}

	out.Reset()
	if err := run([]string{"--workspace", ws, "remote", "status"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatalf("remote status failed: %v", err)
	}
	var snap remote.StatusSnapshot
	if err := json.Unmarshal(out.Bytes(), &snap); err != nil {
		t.Fatalf("invalid status json: %v\n%s", err, out.String())
	}
	if !snap.Enabled || !snap.DirExists || snap.SubmitMode != "checkbox" {
		t.Fatalf("unexpected remote status snapshot: %+v", snap)
	}

	out.Reset()
	if err := run([]string{"--workspace", ws, "remote", "sync"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatalf("remote sync failed: %v", err)
	}

	out.Reset()
	if err := run([]string{"--workspace", ws, "remote", "off"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatalf("remote off failed: %v", err)
	}
	reloaded, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Remote.Enabled {
		t.Fatal("expected remote sync disabled after remote off")
	}
}
