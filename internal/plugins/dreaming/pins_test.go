package dreaming

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestDreamingPinsListUpdateAndBlockAutoRetirement(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.Local)
	if _, _, err := workspace.UpsertPin(p, workspace.PinCard{
		ID:     "proptech-2027-goals",
		Scope:  []string{"justco", "j-ai"},
		When:   "规划或评审 JustCo 需求时",
		What:   "PropTech 2027 目标",
		Source: "/projects/justco/artifacts/proptech-2027-goals.md",
	}, now); err != nil {
		t.Fatal(err)
	}

	plug := New()
	cfg := settings.Defaults()

	var listBuf bytes.Buffer
	if err := plug.RunTool(p, cfg, []string{"pins", "list"}, &listBuf); err != nil {
		t.Fatalf("pins list failed: %v", err)
	}
	var listResp struct {
		OK    bool                `json:"ok"`
		Count int                 `json:"count"`
		Pins  []workspace.PinCard `json:"pins"`
	}
	if err := json.Unmarshal(listBuf.Bytes(), &listResp); err != nil || !listResp.OK || listResp.Count != 1 {
		t.Fatalf("unexpected pins list output: %s err=%v", listBuf.String(), err)
	}

	var updBuf bytes.Buffer
	if err := plug.RunTool(p, cfg, []string{"pins", "update", "--id", "proptech-2027-goals", "--what", "PropTech 2027 目标（P49 已完成）"}, &updBuf); err != nil {
		t.Fatalf("pins update failed: %v", err)
	}
	pins, _ := workspace.ReadPins(p.PinsFile())
	if len(pins) != 1 || !strings.Contains(pins[0].What, "P49 已完成") {
		t.Fatalf("expected pin updated in place, got %+v", pins)
	}

	// Dreaming must mechanically refuse retire and prune on pins.
	for _, forbidden := range [][]string{{"pins", "retire", "--id", "proptech-2027-goals"}, {"pins", "prune"}} {
		var buf bytes.Buffer
		if err := plug.RunTool(p, cfg, forbidden, &buf); err == nil {
			t.Fatalf("expected dreaming %v to be rejected, but succeeded", forbidden)
		}
	}
}
