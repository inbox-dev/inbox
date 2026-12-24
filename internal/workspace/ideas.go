package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultMaxActiveIdeas caps the hot trigger pool so pre-start matching stays fast and accurate.
	DefaultMaxActiveIdeas = 30
	// DefaultIdeaTTLDays expires untouched cards out of the hot pool into cold archive.
	DefaultIdeaTTLDays = 60
	// MaxMatchedIdeasPerTask caps injected cards per new task to prevent false-positive fatigue.
	MaxMatchedIdeasPerTask = 2

	hotIdeasHeader  = "# Ideas & Trigger Memory\n\n<!-- Managed by Inbox (`keep` command & pre-start recall). Edit or delete any section freely. -->\n"
	coldIdeasHeader = "# Cold Ideas Archive\n\n<!-- Retired trigger cards (expired, LRU-evicted, graduated, or discarded). Original task receipts remain under .inbox/tasks/. -->\n"
)

// IdeaCard is a compact pointer card stored in projects/ideas.md (hot trigger pool)
// or projects/ideas-cold.md (retired cold archive).
type IdeaCard struct {
	ID           string `json:"id"`
	Project      string `json:"project,omitempty"`
	When         string `json:"when"`
	What         string `json:"what"`
	Source       string `json:"source,omitempty"`
	Created      string `json:"created,omitempty"`
	LastMatched  string `json:"last_matched,omitempty"`
	MatchedCount int    `json:"matched_count,omitempty"`
	Status       string `json:"status,omitempty"`
	RetiredAt    string `json:"retired_at,omitempty"`
}

// PendingKeep tracks asynchronous trigger-card or pin extraction after an `idea`/`keep`/`pin` command closes a task.
type PendingKeep struct {
	Kind      string    `json:"kind,omitempty"` // "" | "idea" | "pin"
	Note      string    `json:"note,omitempty"`
	Requested string    `json:"requested,omitempty"`
	Status    string    `json:"status,omitempty"` // "pending" | "done" | "failed"
	Attempt   int       `json:"attempt,omitempty"`
	RetryAt   time.Time `json:"retry_at,omitempty"`
	CardID    string    `json:"card_id,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// UpsertIdeaResult summarizes a hot-pool write and any lifecycle retirements triggered by it.
type UpsertIdeaResult struct {
	Card    IdeaCard
	Updated bool
	Expired []string
	Evicted []string
}

func (p Paths) IdeasFile() string     { return filepath.Join(p.ProjectsDir(), "ideas.md") }
func (p Paths) ColdIdeasFile() string { return filepath.Join(p.ProjectsDir(), "ideas-cold.md") }

// HasActiveIdeas reports whether projects/ideas.md contains at least one usable trigger card.
func HasActiveIdeas(p Paths) bool {
	cards, err := ReadIdeas(p.IdeasFile())
	return err == nil && len(cards) > 0
}

// ReadIdeas parses a trigger-card Markdown file. Missing files return nil, nil.
func ReadIdeas(path string) ([]IdeaCard, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseIdeasMarkdown(string(raw)), nil
}

func parseIdeasMarkdown(text string) []IdeaCard {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var cards []IdeaCard
	var current *IdeaCard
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
				current = &IdeaCard{ID: id}
			}
			continue
		}
		if current == nil || !strings.HasPrefix(line, "- ") {
			continue
		}
		applyIdeaField(current, strings.TrimSpace(strings.TrimPrefix(line, "- ")))
	}
	flush()
	return cards
}

func applyIdeaField(card *IdeaCard, kv string) {
	key, val, ok := strings.Cut(kv, ":")
	if !ok {
		return
	}
	val = strings.TrimSpace(val)
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "project":
		card.Project = val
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
	case "status":
		card.Status = val
	case "retired_at":
		card.RetiredAt = val
	}
}

// WriteIdeas atomically serializes trigger cards to Markdown.
func WriteIdeas(path string, cards []IdeaCard, cold bool) error {
	header := hotIdeasHeader
	if cold {
		header = coldIdeasHeader
	}
	var b strings.Builder
	b.WriteString(header)
	for _, card := range cards {
		b.WriteString("\n## " + singleLine(card.ID) + "\n")
		writeIdeaLine(&b, "project", card.Project)
		writeIdeaLine(&b, "when", card.When)
		writeIdeaLine(&b, "what", card.What)
		writeIdeaLine(&b, "source", card.Source)
		writeIdeaLine(&b, "created", card.Created)
		writeIdeaLine(&b, "last_matched", card.LastMatched)
		if card.MatchedCount > 0 {
			fmt.Fprintf(&b, "- matched_count: %d\n", card.MatchedCount)
		}
		if cold {
			writeIdeaLine(&b, "status", card.Status)
			writeIdeaLine(&b, "retired_at", card.RetiredAt)
		}
	}
	return AtomicWrite(path, []byte(b.String()), 0644)
}

func writeIdeaLine(b *strings.Builder, key, val string) {
	if clean := singleLine(val); clean != "" {
		b.WriteString("- " + key + ": " + clean + "\n")
	}
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// LookupIdeas returns active cards matching ids in requested order without modifying files.
func LookupIdeas(p Paths, ids []string) ([]IdeaCard, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	hot, err := ReadIdeas(p.IdeasFile())
	if err != nil || len(hot) == 0 {
		return nil, err
	}
	byID := make(map[string]IdeaCard, len(hot))
	for _, c := range hot {
		byID[c.ID] = c
	}
	seen := map[string]bool{}
	var out []IdeaCard
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		card, ok := byID[id]
		if !ok {
			continue
		}
		seen[id] = true
		out = append(out, card)
		if len(out) >= MaxMatchedIdeasPerTask {
			break
		}
	}
	return out, nil
}

// RecordIdeaMatches increments matched_count and refreshes last_matched for matched hot cards.
func RecordIdeaMatches(p Paths, ids []string, now time.Time) ([]IdeaCard, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	hot, err := ReadIdeas(p.IdeasFile())
	if err != nil || len(hot) == 0 {
		return nil, err
	}
	index := make(map[string]int, len(hot))
	for i, c := range hot {
		index[c.ID] = i
	}
	today := now.Format("2006-01-02")
	seen := map[string]bool{}
	var matched []IdeaCard
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		pos, ok := index[id]
		if !ok {
			continue
		}
		seen[id] = true
		hot[pos].MatchedCount++
		hot[pos].LastMatched = today
		matched = append(matched, hot[pos])
		if len(matched) >= MaxMatchedIdeasPerTask {
			break
		}
	}
	if len(matched) == 0 {
		return nil, nil
	}
	if err := WriteIdeas(p.IdeasFile(), hot, false); err != nil {
		return nil, err
	}
	return matched, nil
}
