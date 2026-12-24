package runner

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var pinsFileMu sync.Mutex

// buildPinsMatchCatalog lists standing pins that require semantic matching by the
// pre-start classifier. Scoped pins are omitted when knownProject is already fixed
// because in-scope pins attach deterministically and out-of-scope pins are blocked.
func buildPinsMatchCatalog(paths workspace.Paths, knownProject string) (string, int) {
	cards, err := workspace.ReadPins(paths.PinsFile())
	if err != nil || len(cards) == 0 {
		return "", 0
	}
	proj := strings.TrimSpace(knownProject)
	lines := make([]string, 0, len(cards))
	for _, c := range cards {
		if c.ID == "" || c.When == "" {
			continue
		}
		if proj != "" && len(c.Scope) > 0 {
			continue
		}
		what := truncateRunes(c.What, 140)
		scopeLabel := "global"
		if len(c.Scope) > 0 {
			scopeLabel = strings.Join(c.Scope, ", ")
		}
		lines = append(lines, fmt.Sprintf("- %s | scope: %s | when: %s | what: %s", c.ID, scopeLabel, c.When, what))
	}
	return strings.Join(lines, "\n"), len(lines)
}

// applyMatchedPins combines deterministic in-scope pins for project with any
// classifier-selected semantic pins, enforcing hard scope isolation so scoped
// pins never leak into unrelated registered projects.
func applyMatchedPins(paths workspace.Paths, project string, semanticIDs []string) []string {
	pinsFileMu.Lock()
	defer pinsFileMu.Unlock()
	cards, err := workspace.ReadPins(paths.PinsFile())
	if err != nil || len(cards) == 0 {
		return nil
	}
	byID := make(map[string]workspace.PinCard, len(cards))
	for _, c := range cards {
		byID[strings.ToLower(c.ID)] = c
	}
	seen := map[string]bool{}
	var candidates []string
	add := func(id string) {
		key := strings.TrimSpace(strings.ToLower(id))
		if key == "" || seen[key] {
			return
		}
		card, ok := byID[key]
		if !ok || !workspace.PinAllowedForProject(card, project) {
			return
		}
		seen[key] = true
		candidates = append(candidates, card.ID)
	}
	for _, c := range cards {
		if workspace.ScopeMatchesProject(c.Scope, project) {
			add(c.ID)
		}
	}
	for _, raw := range semanticIDs {
		add(raw)
	}
	if len(candidates) == 0 {
		return nil
	}
	matched, err := workspace.RecordPinMatches(paths, candidates, time.Now())
	if err != nil || len(matched) == 0 {
		return nil
	}
	ids := make([]string, 0, len(matched))
	for _, c := range matched {
		ids = append(ids, c.ID)
	}
	return ids
}

// reconcilePinsForProjectSwitch updates matched pins when a task's project changes:
// drops pins scoped to the old project, keeps global pins, and attaches pins scoped
// to newProject.
func reconcilePinsForProjectSwitch(paths workspace.Paths, prevIDs []string, newProject string) []string {
	cards, err := workspace.ReadPins(paths.PinsFile())
	if err != nil || len(cards) == 0 {
		return nil
	}
	byID := make(map[string]workspace.PinCard, len(cards))
	for _, c := range cards {
		byID[strings.ToLower(c.ID)] = c
	}
	var keptGlobal []string
	for _, raw := range prevIDs {
		if c, ok := byID[strings.TrimSpace(strings.ToLower(raw))]; ok && len(c.Scope) == 0 {
			keptGlobal = append(keptGlobal, c.ID)
		}
	}
	return applyMatchedPins(paths, newProject, keptGlobal)
}

func pinnedAnchorsBlock(root, task string, resume bool) string {
	if resume || strings.TrimSpace(task) == "" {
		return ""
	}
	meta, err := workspace.ReadMeta(task)
	if err != nil || len(meta.MatchedPins) == 0 {
		return ""
	}
	cards, err := workspace.LookupPins(workspace.New(root), meta.MatchedPins)
	if err != nil || len(cards) == 0 {
		return ""
	}
	var lines []string
	for _, c := range cards {
		if !workspace.PinAllowedForProject(c, meta.Project) {
			continue
		}
		line := fmt.Sprintf("- [%s] %s", c.ID, c.What)
		if src := resolveIdeaSourceAbs(root, c.Source); src != "" {
			line += " (source: " + src + ")"
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[PINNED_ANCHORS]\n")
	b.WriteString("Long-term standing goals/principles active for this task (read the source file when specifics matter).\n")
	b.WriteString("For new requests, features, prioritization, planning, reviews, or product/design decisions, proactively include a brief 1-2 sentence alignment/course-correction callout stating: (1) which pinned goal/project/deadline this connects to or can reuse, OR (2) if it sits outside pinned priorities or conflicts with a pinned deadline/boundary. Stay quiet only for purely mechanical bugfixes, log lookups, or routine checks:\n")
	for _, line := range lines {
		b.WriteString(line + "\n")
	}
	return strings.TrimSpace(b.String())
}

func formatMatchedMemoryLines(taskDir string, matchedPins, matchedIdeas []string, lang string) string {
	var b strings.Builder
	if pinsLine := formatMatchedPinsLine(taskDir, matchedPins, lang); pinsLine != "" {
		b.WriteString(pinsLine)
	}
	if ideasLine := formatMatchedIdeasLine(taskDir, matchedIdeas, lang); ideasLine != "" {
		b.WriteString(ideasLine)
	}
	return b.String()
}

func formatMatchedPinsLine(taskDir string, matchedIDs []string, lang string) string {
	if len(matchedIDs) == 0 {
		return ""
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(taskDir)))
	paths := workspace.New(root)
	pinSet := pinIDSet(paths.PinsFile())
	seen := map[string]bool{}
	items := make([]string, 0, len(matchedIDs))
	for _, raw := range matchedIDs {
		id := strings.TrimSpace(strings.ToLower(raw))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if pinSet[id] {
			items = append(items, labeledIdeaLink(id, paths.PinsFile(), taskDir))
		} else {
			items = append(items, "`"+cleanInlineCode(id)+"`")
		}
	}
	if len(items) == 0 {
		return ""
	}
	return "- " + i18n.Tf(lang, "receipt.session.matched_pins", strings.Join(items, " · ")) + "\n"
}

func knownProjectForClassification(meta workspace.Meta) string {
	if meta.Naming != nil && meta.Naming.Project {
		return ""
	}
	return strings.TrimSpace(meta.Project)
}

func hasMemoryResultKey(raw map[string]json.RawMessage) bool {
	if _, ok := raw["matched_ideas"]; ok {
		return true
	}
	_, ok := raw["matched_pins"]
	return ok
}

func pinIDSet(path string) map[string]bool {
	cards, err := workspace.ReadPins(path)
	if err != nil || len(cards) == 0 {
		return nil
	}
	set := make(map[string]bool, len(cards))
	for _, c := range cards {
		if id := strings.TrimSpace(strings.ToLower(c.ID)); id != "" {
			set[id] = true
		}
	}
	return set
}
