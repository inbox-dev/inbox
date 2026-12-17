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

func TestDreamingIdeasToolLifecycle(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Config{}
	plugin := New()

	// Seed one fresh card and one expired card (>60 days old).
	now := time.Now()
	if _, err := workspace.UpsertIdea(p, workspace.IdeaCard{
		ID:      "active-card",
		Project: "inbox",
		When:    "working on receipts",
		What:    "initial draft",
		Source:  "/.inbox/tasks/t1/receipt.md",
	}, now, 30, 60); err != nil {
		t.Fatal(err)
	}
	expiredDate := now.AddDate(0, 0, -75).Format("2006-01-02")
	cards, err := workspace.ReadIdeas(p.IdeasFile())
	if err != nil {
		t.Fatal(err)
	}
	cards = append(cards, workspace.IdeaCard{
		ID:          "stale-card",
		When:        "old trigger",
		What:        "old summary",
		Created:     expiredDate,
		LastMatched: expiredDate,
	})
	if err := workspace.WriteIdeas(p.IdeasFile(), cards, false); err != nil {
		t.Fatal(err)
	}

	// 1. list
	var out bytes.Buffer
	if err := plugin.RunTool(p, cfg, []string{"ideas", "list"}, &out); err != nil {
		t.Fatalf("ideas list: %v", err)
	}
	var listResp struct {
		OK    bool                 `json:"ok"`
		Count int                  `json:"count"`
		Ideas []workspace.IdeaCard `json:"ideas"`
	}
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil || !listResp.OK || listResp.Count != 2 {
		t.Fatalf("unexpected list output: %s (err=%v)", out.String(), err)
	}

	// 2. update
	out.Reset()
	if err := plugin.RunTool(p, cfg, []string{
		"ideas", "update",
		"--id", "active-card",
		"--what", "receipt visibility shipped",
		"--source", "/.inbox/tasks/t2/receipt.md",
	}, &out); err != nil {
		t.Fatalf("ideas update: %v", err)
	}
	hot, err := workspace.ReadIdeas(p.IdeasFile())
	if err != nil || len(hot) != 2 || hot[0].What != "receipt visibility shipped" || hot[0].Source != "/.inbox/tasks/t2/receipt.md" {
		t.Fatalf("expected updated active card, got %+v err=%v", hot, err)
	}

	// 3. prune removes expired stale-card
	out.Reset()
	if err := plugin.RunTool(p, cfg, []string{"ideas", "prune"}, &out); err != nil {
		t.Fatalf("ideas prune: %v", err)
	}
	if !strings.Contains(out.String(), "stale-card") {
		t.Fatalf("expected prune output to include stale-card: %s", out.String())
	}

	// 4. retire moves active-card to ideas-cold.md as graduated
	out.Reset()
	if err := plugin.RunTool(p, cfg, []string{"ideas", "retire", "--id", "active-card", "--status", "graduated"}, &out); err != nil {
		t.Fatalf("ideas retire: %v", err)
	}
	hot, _ = workspace.ReadIdeas(p.IdeasFile())
	if len(hot) != 0 {
		t.Fatalf("expected 0 active cards after prune+retire, got %+v", hot)
	}
	cold, err := workspace.ReadIdeas(p.ColdIdeasFile())
	if err != nil || len(cold) != 2 || cold[0].ID != "active-card" || cold[0].Status != "graduated" {
		t.Fatalf("unexpected cold archive: %+v err=%v", cold, err)
	}

	// 5. prompts maintain-ideas is embedded and readable
	out.Reset()
	if err := plugin.RunTool(p, cfg, []string{"prompts", "maintain-ideas"}, &out); err != nil {
		t.Fatalf("prompts maintain-ideas: %v", err)
	}
	if !strings.Contains(out.String(), "inbox plugin dreaming ideas retire") {
		t.Fatalf("unexpected maintain-ideas prompt:\n%s", out.String())
	}

	// 6. invalid status rejected
	out.Reset()
	if err := plugin.RunTool(p, cfg, []string{"ideas", "retire", "--id", "missing", "--status", "bogus"}, &out); err == nil {
		t.Fatalf("expected error for invalid retire status")
	}
}
