package workspace

import (
	"fmt"
	"os"
	"testing"
	"time"
)

func TestPinsLifecycleHideWhenEmptyAndNeverExpire(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if p.PinsFile() != p.ProjectsDir()+string(os.PathSeparator)+"pins.md" {
		t.Fatalf("PinsFile() = %q, want under projects/pins.md", p.PinsFile())
	}
	if _, err := os.Stat(p.PinsFile()); !os.IsNotExist(err) {
		t.Fatalf("projects/pins.md must not exist when empty, err=%v", err)
	}

	oldTime := time.Date(2025, 1, 1, 10, 0, 0, 0, time.Local)
	card, updated, err := UpsertPin(p, PinCard{
		ID:     "proptech-2027-goals",
		Scope:  []string{"justco", "j-ai", "j-ai"},
		When:   "规划排期或评估需求优先级时",
		What:   "PropTech 2027 年度目标与 90 项路线图",
		Source: "/projects/justco/artifacts/proptech-2027-goals.md",
	}, oldTime)
	if err != nil || updated {
		t.Fatalf("first UpsertPin failed: card=%+v updated=%v err=%v", card, updated, err)
	}
	if len(card.Scope) != 2 || card.Scope[0] != "justco" || card.Scope[1] != "j-ai" {
		t.Fatalf("expected deduplicated scope [justco j-ai], got %+v", card.Scope)
	}

	// Upsert 35 additional pins a year later: original pin must NEVER expire or be evicted.
	later := oldTime.AddDate(1, 0, 0)
	for i := 1; i <= 35; i++ {
		if _, _, err := UpsertPin(p, PinCard{
			ID:   fmt.Sprintf("extra-pin-%02d", i),
			When: "when",
			What: "what",
		}, later); err != nil {
			t.Fatal(err)
		}
	}
	all, err := ReadPins(p.PinsFile())
	if err != nil || len(all) != 36 {
		t.Fatalf("expected all 36 pins preserved without TTL/LRU eviction, got %d err=%v", len(all), err)
	}

	// RecordPinMatches increments matched_count and preserves order.
	matched, err := RecordPinMatches(p, []string{"proptech-2027-goals"}, later)
	if err != nil || len(matched) != 1 || matched[0].MatchedCount != 1 {
		t.Fatalf("RecordPinMatches failed: matched=%+v err=%v", matched, err)
	}

	// UpdatePin edits in place while keeping created and matched_count intact.
	newWhat := "PropTech 2027 目标（Q1 进展刷新）"
	patched, ok, err := UpdatePin(p, "proptech-2027-goals", PinPatch{What: &newWhat})
	if err != nil || !ok || patched.What != newWhat || patched.Created != "2025-01-01" || patched.MatchedCount != 1 {
		t.Fatalf("UpdatePin unexpected result: %+v ok=%v err=%v", patched, ok, err)
	}

	// Removing all pins removes pins.md so root stays clean like later/.
	for _, c := range all {
		if removed, err := RemovePin(p, c.ID); err != nil || !removed {
			t.Fatalf("RemovePin(%s) failed: removed=%v err=%v", c.ID, removed, err)
		}
	}
	if _, err := os.Stat(p.PinsFile()); !os.IsNotExist(err) {
		t.Fatalf("expected pins.md to be hidden/removed once empty, stat err=%v", err)
	}
}

func TestPinScopeFirewallAndSemanticChecks(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.Local)
	if _, _, err := UpsertPin(p, PinCard{
		ID:    "work-goals",
		Scope: []string{"justco", "j-ai"},
		When:  "justco planning",
		What:  "2027 work roadmap",
	}, now); err != nil {
		t.Fatal(err)
	}

	pins, _ := ReadPins(p.PinsFile())
	work := pins[0]
	if !PinAllowedForProject(work, "j-ai") || !PinAllowedForProject(work, "justco") {
		t.Fatalf("in-scope projects must be allowed")
	}
	if PinAllowedForProject(work, "varden") || PinAllowedForProject(work, "inbox") {
		t.Fatalf("out-of-scope registered projects must be hard-blocked")
	}
	if !PinAllowedForProject(work, "") || !PinAllowedForProject(work, DefaultProjectDir) {
		t.Fatalf("uncategorized tasks must remain eligible for semantic pin matching")
	}

	// Only scoped pin exists -> HasSemanticPins is false for fixed project, true for auto/empty.
	if HasSemanticPins(p, "varden") || HasSemanticPins(p, "j-ai") {
		t.Fatalf("scoped-only pins should not trigger semantic classifier for known project")
	}
	if !HasSemanticPins(p, "") {
		t.Fatalf("scoped pin should still participate in semantic matching when project is auto/empty")
	}

	// Add a global pin -> HasSemanticPins becomes true for any project.
	if _, _, err := UpsertPin(p, PinCard{
		ID:   "personal-boundary",
		When: "career anxiety or overbuilding tools",
		What: "Guard family boundaries and validate real need before building new tools",
	}, now); err != nil {
		t.Fatal(err)
	}
	if !HasSemanticPins(p, "varden") {
		t.Fatalf("global pin must trigger semantic matching")
	}
	scoped, err := ResolveScopedPinIDs(p, "j-ai")
	if err != nil || len(scoped) != 1 || scoped[0] != "work-goals" {
		t.Fatalf("ResolveScopedPinIDs(j-ai) = %+v err=%v", scoped, err)
	}
	if sec := renderProjectPinsSection(p, "j-ai"); sec == "" || sec != "## Pinned Anchors\n\n- [work-goals](../pins.md#work-goals): 2027 work roadmap\n\n" {
		t.Fatalf("unexpected project index pins section for j-ai: %q", sec)
	}
	if sec := renderProjectPinsSection(p, "varden"); sec != "" {
		t.Fatalf("out-of-scope project index must not list work pin: %q", sec)
	}
	if banner := renderRootPinsBanner(p); banner != " Standing pins: [pins.md](pins.md)." {
		t.Fatalf("unexpected root index pins banner: %q", banner)
	}
}
