package workspace

import (
	"testing"
	"time"
)

func TestIdeasUpsertMergeTTLExpiryAndLRUEviction(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if HasActiveIdeas(p) {
		t.Fatal("empty workspace should not have active ideas")
	}

	day1 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.Local)
	res1, err := UpsertIdea(p, IdeaCard{
		ID:      "old-stale-idea",
		Project: "app",
		When:    "Touching legacy billing webhooks",
		What:    "Add idempotency key table before retry queue",
		Source:  "/.inbox/tasks/old-1/receipt.md",
	}, day1, 3, 60)
	if err != nil || res1.Updated {
		t.Fatalf("insert 1: %+v err=%v", res1, err)
	}

	day40 := day1.AddDate(0, 0, 40)
	if _, err := UpsertIdea(p, IdeaCard{
		ID:      "sales-offboarding-fallback",
		Project: "j-ai",
		When:    "涉及 JForce 销售分派/空池、销售离职/请假、或新市场上线配置时",
		What:    "多市场销售离职与 OOO 兜底 5 步设计",
		Source:  "/.inbox/tasks/t-2/receipt.md",
	}, day40, 3, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := UpsertIdea(p, IdeaCard{
		ID:      "sandbox-runtime",
		Project: "j-ai",
		When:    "Designing isolated tool execution sandboxes",
		What:    "Single-pod K8s sandbox v1",
		Source:  "/.inbox/tasks/t-3/receipt.md",
	}, day40.AddDate(0, 0, 1), 3, 60); err != nil {
		t.Fatal(err)
	}

	// Simulate match on sales-offboarding-fallback so it becomes fresher than sandbox-runtime.
	day50 := day1.AddDate(0, 0, 50)
	matched, err := RecordIdeaMatches(p, []string{"sales-offboarding-fallback", "sales-offboarding-fallback", "missing-id"}, day50)
	if err != nil || len(matched) != 1 || matched[0].MatchedCount != 1 || matched[0].LastMatched != "2026-11-20" {
		t.Fatalf("RecordIdeaMatches: %+v err=%v", matched, err)
	}

	// In-place upsert preserves Created and MatchedCount while refreshing LastMatched and What.
	day55 := day1.AddDate(0, 0, 55)
	up, err := UpsertIdea(p, IdeaCard{
		ID:      "sales-offboarding-fallback",
		Project: "j-ai",
		When:    "涉及 JForce 销售分派/空池或销售离职请假",
		What:    "多市场销售离职与 OOO 兜底 5 步设计（更新版）",
		Source:  "/.inbox/tasks/t-2b/receipt.md",
	}, day55, 3, 60)
	if err != nil || !up.Updated || up.Card.Created != "2026-11-10" || up.Card.MatchedCount != 1 || up.Card.LastMatched != "2026-11-25" {
		t.Fatalf("in-place upsert mismatch: %+v err=%v", up, err)
	}

	// On day 70 (>60 days after day1), old-stale-idea expires automatically when inserting a new card.
	day70 := day1.AddDate(0, 0, 70)
	resExp, err := UpsertIdea(p, IdeaCard{
		ID:      "remote-markdown-sync",
		Project: "inbox",
		When:    "Working on iCloud or mobile Markdown sync",
		What:    "Slim synced folder with checkbox pull",
		Source:  "/.inbox/tasks/t-4/receipt.md",
	}, day70, 3, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(resExp.Expired) != 1 || resExp.Expired[0] != "old-stale-idea" {
		t.Fatalf("expected old-stale-idea expired, got %+v", resExp)
	}

	// Adding a 4th active card with maxActive=3 evicts the least-recently-active card (sandbox-runtime).
	resEvict, err := UpsertIdea(p, IdeaCard{
		ID:      "eval-ci-gate",
		Project: "j-ai",
		When:    "Adding workflow CI gates",
		What:    "Zero-token stub sandbox gate",
		Source:  "/.inbox/tasks/t-5/receipt.md",
	}, day70, 3, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(resEvict.Evicted) != 1 || resEvict.Evicted[0] != "sandbox-runtime" {
		t.Fatalf("expected sandbox-runtime evicted, got %+v", resEvict)
	}

	hot, err := ReadIdeas(p.IdeasFile())
	if err != nil || len(hot) != 3 {
		t.Fatalf("hot cards = %d (want 3), err=%v", len(hot), err)
	}
	cold, err := ReadIdeas(p.ColdIdeasFile())
	if err != nil || len(cold) != 2 {
		t.Fatalf("cold cards = %+v (want 2), err=%v", cold, err)
	}
	if cold[0].ID != "sandbox-runtime" || cold[0].Status != "evicted" || cold[1].ID != "old-stale-idea" || cold[1].Status != "expired" {
		t.Fatalf("unexpected cold archive order/status: %+v", cold)
	}

	// Retire an active card manually as graduated.
	retired, err := RetireIdea(p, "eval-ci-gate", "graduated", day70)
	if err != nil || !retired {
		t.Fatalf("RetireIdea: retired=%v err=%v", retired, err)
	}
	hot, _ = ReadIdeas(p.IdeasFile())
	if len(hot) != 2 {
		t.Fatalf("hot after retire = %d, want 2", len(hot))
	}
}

func TestRecordIdeaMatchesCapsAtTwo(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.Local)
	for _, id := range []string{"idea-a", "idea-b", "idea-c"} {
		if _, err := UpsertIdea(p, IdeaCard{ID: id, When: "trigger " + id, What: "summary " + id}, now, 10, 60); err != nil {
			t.Fatal(err)
		}
	}
	matched, err := RecordIdeaMatches(p, []string{"idea-a", "idea-b", "idea-c"}, now)
	if err != nil || len(matched) != MaxMatchedIdeasPerTask {
		t.Fatalf("RecordIdeaMatches cap failed: %+v err=%v", matched, err)
	}
	lookedUp, err := LookupIdeas(p, []string{"idea-a", "idea-b", "idea-c"})
	if err != nil || len(lookedUp) != MaxMatchedIdeasPerTask {
		t.Fatalf("LookupIdeas cap failed: %+v err=%v", lookedUp, err)
	}
}

func TestUpdateIdeaPreservesActivityMetadata(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	day1 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.Local)
	if _, err := UpsertIdea(p, IdeaCard{
		ID:      "sandbox-runtime",
		Project: "j-ai",
		When:    "building sandbox runtime",
		What:    "initial proposal",
		Source:  "/.inbox/tasks/old/receipt.md",
	}, day1, 10, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordIdeaMatches(p, []string{"sandbox-runtime"}, day1.AddDate(0, 0, 5)); err != nil {
		t.Fatal(err)
	}

	newWhat := "MVP deployed in staging; pending prod rollout"
	newSource := "/.inbox/tasks/new/receipt.md"
	updated, ok, err := UpdateIdea(p, "sandbox-runtime", IdeaPatch{What: &newWhat, Source: &newSource})
	if err != nil || !ok {
		t.Fatalf("UpdateIdea failed: ok=%v err=%v", ok, err)
	}
	if updated.What != newWhat || updated.Source != newSource {
		t.Fatalf("unexpected updated fields: %+v", updated)
	}
	if updated.Created != "2026-11-01" || updated.LastMatched != "2026-11-06" || updated.MatchedCount != 1 {
		t.Fatalf("UpdateIdea mutated activity metadata: %+v", updated)
	}

	if _, ok, err := UpdateIdea(p, "does-not-exist", IdeaPatch{What: &newWhat}); err != nil || ok {
		t.Fatalf("expected missing idea to return ok=false, err=nil; got ok=%v err=%v", ok, err)
	}
	empty := "   "
	if _, _, err := UpdateIdea(p, "sandbox-runtime", IdeaPatch{What: &empty}); err == nil {
		t.Fatalf("expected empty what to return validation error")
	}
}
