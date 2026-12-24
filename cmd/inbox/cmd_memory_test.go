package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestPinAndIdeaCLICommands(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{
		"justco": p.Root,
		"j-ai":   p.Root,
		"varden": p.Root,
	}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	// Unknown project in --scope is rejected.
	var out, errOut bytes.Buffer
	err := run([]string{"--workspace", p.Root, "pin", "upsert", "--id", "bad-scope", "--scope", "justco,nope", "--what", "test"}, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "unknown project") {
		t.Fatalf("expected unknown project error for --scope, got %v", err)
	}

	// Valid pin upsert writes pins.md and returns JSON.
	out.Reset()
	if err := run([]string{
		"--workspace", p.Root, "pin", "upsert",
		"--id", "proptech-2027-goals",
		"--scope", "justco, j-ai",
		"--when", "规划排期或评估需求时",
		"--what", "PropTech 2027 年度目标与 90 项路线图",
		"--source", "/projects/justco/artifacts/proptech-2027-goals.md",
	}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("pin upsert failed: %v", err)
	}
	var upsertResp struct {
		OK      bool              `json:"ok"`
		Updated bool              `json:"updated"`
		Pin     workspace.PinCard `json:"pin"`
	}
	if err := json.Unmarshal(out.Bytes(), &upsertResp); err != nil || !upsertResp.OK || upsertResp.Updated || upsertResp.Pin.ID != "proptech-2027-goals" {
		t.Fatalf("unexpected pin upsert response: %s err=%v", out.String(), err)
	}

	// pin list returns the saved pin.
	out.Reset()
	if err := run([]string{"--workspace", p.Root, "pin", "list"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("pin list failed: %v", err)
	}
	if !strings.Contains(out.String(), "proptech-2027-goals") {
		t.Fatalf("pin list missing saved pin: %s", out.String())
	}

	// pin remove deletes the last pin and auto-hides pins.md.
	out.Reset()
	if err := run([]string{"--workspace", p.Root, "pin", "remove", "--id", "proptech-2027-goals"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("pin remove failed: %v", err)
	}
	if _, err := os.Stat(p.PinsFile()); !os.IsNotExist(err) {
		t.Fatalf("expected pins.md to be removed when empty, err=%v", err)
	}

	// idea upsert -> list -> retire lifecycle works cleanly.
	out.Reset()
	if err := run([]string{
		"--workspace", p.Root, "idea", "upsert",
		"--id", "jai-retry-guard",
		"--project", "j-ai",
		"--when", "修改邮件重试逻辑时",
		"--what", "增加幂等锁防止重复发信",
	}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("idea upsert failed: %v", err)
	}
	out.Reset()
	if err := run([]string{"--workspace", p.Root, "idea", "list"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("idea list failed: %v", err)
	}
	if !strings.Contains(out.String(), "jai-retry-guard") {
		t.Fatalf("idea list missing saved idea: %s", out.String())
	}
	out.Reset()
	if err := run([]string{"--workspace", p.Root, "idea", "retire", "--id", "jai-retry-guard", "--status", "graduated"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("idea retire failed: %v", err)
	}
	hot, _ := workspace.ReadIdeas(p.IdeasFile())
	cold, _ := workspace.ReadIdeas(p.ColdIdeasFile())
	if len(hot) != 0 || len(cold) != 1 || cold[0].Status != "graduated" {
		t.Fatalf("expected idea retired to cold archive, hot=%+v cold=%+v", hot, cold)
	}
}
