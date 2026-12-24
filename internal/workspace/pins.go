package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// MaxMatchedPinsPerTask caps injected standing pins per task without competing
	// against MaxMatchedIdeasPerTask.
	MaxMatchedPinsPerTask = 4

	pinsHeader = "# Pinned Anchors\n\n<!-- Managed by Inbox (`pin` command). Standing goals & principles never expire automatically; edit or delete any section freely. -->\n"
)

// PinCard is a standing long-term anchor stored in projects/pins.md.
// Unlike IdeaCard, pins never expire by TTL and are never LRU-evicted.
type PinCard struct {
	ID           string   `json:"id"`
	Scope        []string `json:"scope,omitempty"`
	When         string   `json:"when"`
	What         string   `json:"what"`
	Source       string   `json:"source,omitempty"`
	Created      string   `json:"created,omitempty"`
	LastMatched  string   `json:"last_matched,omitempty"`
	MatchedCount int      `json:"matched_count,omitempty"`
}

// PinPatch describes optional fields to update in place on a standing pin.
type PinPatch struct {
	Scope  *[]string
	When   *string
	What   *string
	Source *string
}

func (p Paths) PinsFile() string { return filepath.Join(p.ProjectsDir(), "pins.md") }

// HasActivePins reports whether projects/pins.md contains at least one usable standing pin.
func HasActivePins(p Paths) bool {
	cards, err := ReadPins(p.PinsFile())
	return err == nil && len(cards) > 0
}

// HasSemanticPins reports whether pre-start semantic pin matching is needed for a task
// whose initial project key is project (empty when auto-routed).
func HasSemanticPins(p Paths, project string) bool {
	cards, err := ReadPins(p.PinsFile())
	if err != nil || len(cards) == 0 {
		return false
	}
	proj := strings.TrimSpace(project)
	for _, c := range cards {
		if c.ID == "" || c.When == "" {
			continue
		}
		if len(c.Scope) == 0 || proj == "" {
			return true
		}
	}
	return false
}

// HasActiveMemory reports whether either trigger ideas or semantic pins require
// pre-start matching for a task with the given initial project key.
func HasActiveMemory(p Paths, project string) bool {
	return HasActiveIdeas(p) || HasSemanticPins(p, project)
}

// ReadPins parses pins.md. Missing files return nil, nil.
func ReadPins(path string) ([]PinCard, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parsePinsMarkdown(string(raw)), nil
}

func parsePinsMarkdown(text string) []PinCard {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var cards []PinCard
	var current *PinCard
	flush := func() {
		if current == nil {
			return
		}
		if current.ID != "" && (current.When != "" || current.What != "") {
			cards = append(cards, *current)
		}
		current = nil
	}
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "## ") {
			flush()
			id := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if id != "" {
				current = &PinCard{ID: id}
			}
			continue
		}
		if current == nil || !strings.HasPrefix(line, "- ") {
			continue
		}
		applyPinField(current, strings.TrimSpace(strings.TrimPrefix(line, "- ")))
	}
	flush()
	return cards
}

func applyPinField(card *PinCard, kv string) {
	key, val, ok := strings.Cut(kv, ":")
	if !ok {
		return
	}
	val = strings.TrimSpace(val)
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "scope", "projects":
		card.Scope = ParsePinScope(val)
	case "when":
		card.When = val
	case "what":
		card.What = val
	case "source":
		card.Source = val
	case "created":
		card.Created = val
	case "last_matched":
		card.LastMatched = val
	case "matched_count":
		if n, err := strconv.Atoi(val); err == nil && n >= 0 {
			card.MatchedCount = n
		}
	}
}

// ParsePinScope splits and sanitizes a comma-separated project scope list.
func ParsePinScope(raw string) []string {
	return NormalizePinScope(strings.Split(raw, ","))
}

// NormalizePinScope trims, validates, and deduplicates project keys in order.
func NormalizePinScope(raw []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, item := range raw {
		proj := singleLine(item)
		if proj == "" || strings.EqualFold(proj, "global") || strings.EqualFold(proj, "all") || strings.EqualFold(proj, "*") {
			continue
		}
		if !SafeProjectName(proj) || seen[proj] {
			continue
		}
		seen[proj] = true
		out = append(out, proj)
	}
	return out
}

// WritePins atomically serializes standing pins to projects/pins.md, removing it when
// empty so projects/ stays clean until the user pins an anchor.
func WritePins(path string, cards []PinCard) error {
	if len(cards) == 0 {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var b strings.Builder
	b.WriteString(pinsHeader)
	for _, card := range cards {
		b.WriteString("\n## " + singleLine(card.ID) + "\n")
		if scope := NormalizePinScope(card.Scope); len(scope) > 0 {
			writeIdeaLine(&b, "scope", strings.Join(scope, ", "))
		}
		writeIdeaLine(&b, "when", card.When)
		writeIdeaLine(&b, "what", card.What)
		writeIdeaLine(&b, "source", card.Source)
		writeIdeaLine(&b, "created", card.Created)
		writeIdeaLine(&b, "last_matched", card.LastMatched)
		if card.MatchedCount > 0 {
			fmt.Fprintf(&b, "- matched_count: %d\n", card.MatchedCount)
		}
	}
	return AtomicWrite(path, []byte(b.String()), 0644)
}

// ScopeMatchesProject reports whether a pin's explicit scope includes project.
func ScopeMatchesProject(scope []string, project string) bool {
	proj := strings.TrimSpace(project)
	if proj == "" || strings.EqualFold(proj, DefaultProjectDir) || len(scope) == 0 {
		return false
	}
	for _, s := range scope {
		if strings.EqualFold(strings.TrimSpace(s), proj) {
			return true
		}
	}
	return false
}

// PinAllowedForProject enforces hard scope isolation so domain-scoped pins never
// leak into unrelated registered projects.
func PinAllowedForProject(card PinCard, project string) bool {
	if len(card.Scope) == 0 {
		return true
	}
	proj := strings.TrimSpace(project)
	if proj == "" || strings.EqualFold(proj, DefaultProjectDir) {
		return true
	}
	return ScopeMatchesProject(card.Scope, proj)
}

// ResolveScopedPinIDs returns IDs of pins explicitly scoped to project.
func ResolveScopedPinIDs(p Paths, project string) ([]string, error) {
	proj := strings.TrimSpace(project)
	if proj == "" || strings.EqualFold(proj, DefaultProjectDir) {
		return nil, nil
	}
	cards, err := ReadPins(p.PinsFile())
	if err != nil || len(cards) == 0 {
		return nil, err
	}
	var ids []string
	for _, c := range cards {
		if ScopeMatchesProject(c.Scope, proj) {
			ids = append(ids, c.ID)
		}
	}
	return ids, nil
}

// LookupPins returns standing pins matching ids in requested order without modifying files.
func LookupPins(p Paths, ids []string) ([]PinCard, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	pins, err := ReadPins(p.PinsFile())
	if err != nil || len(pins) == 0 {
		return nil, err
	}
	byID := make(map[string]PinCard, len(pins))
	for _, c := range pins {
		byID[c.ID] = c
	}
	seen := map[string]bool{}
	var out []PinCard
	for _, raw := range ids {
		id := strings.TrimSpace(strings.ToLower(raw))
		if id == "" || seen[id] {
			continue
		}
		card, ok := byID[id]
		if !ok {
			continue
		}
		seen[id] = true
		out = append(out, card)
		if len(out) >= MaxMatchedPinsPerTask {
			break
		}
	}
	return out, nil
}

func renderProjectPinsSection(p Paths, project string) string {
	cards, err := ReadPins(p.PinsFile())
	if err != nil || len(cards) == 0 {
		return ""
	}
	var b strings.Builder
	for _, c := range cards {
		if !ScopeMatchesProject(c.Scope, project) {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("## Pinned Anchors\n\n")
		}
		fmt.Fprintf(&b, "- [%s](../pins.md#%s): %s\n", escapeMDLabel(c.ID), encodeMDTarget(c.ID), c.What)
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteString("\n")
	return b.String()
}

func renderRootPinsBanner(p Paths) string {
	if !HasActivePins(p) {
		return ""
	}
	return " Standing pins: [pins.md](pins.md)."
}
