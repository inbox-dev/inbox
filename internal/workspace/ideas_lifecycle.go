package workspace

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// UpsertIdea inserts or updates a trigger card in projects/ideas.md, expiring stale
// entries past ttlDays and LRU-evicting surplus entries above maxActive into ideas-cold.md.
func UpsertIdea(p Paths, card IdeaCard, now time.Time, maxActive, ttlDays int) (UpsertIdeaResult, error) {
	if maxActive <= 0 {
		maxActive = DefaultMaxActiveIdeas
	}
	if ttlDays <= 0 {
		ttlDays = DefaultIdeaTTLDays
	}
	today := now.Format("2006-01-02")
	card = normalizeIdeaCard(card, today)
	if card.ID == "" {
		return UpsertIdeaResult{}, errors.New("idea card id is empty")
	}
	if card.When == "" || card.What == "" {
		return UpsertIdeaResult{}, errors.New("idea card requires both when and what")
	}
	hot, err := ReadIdeas(p.IdeasFile())
	if err != nil {
		return UpsertIdeaResult{}, err
	}
	hot, coldOut, expiredIDs := expireIdeas(hot, card.ID, now, ttlDays)
	hot, card, updated := mergeUpsertIdea(hot, card, today)
	hot, evicted, evictedIDs := evictSurplusIdeas(hot, card.ID, maxActive, today)
	coldOut = append(coldOut, evicted...)
	if err := WriteIdeas(p.IdeasFile(), hot, false); err != nil {
		return UpsertIdeaResult{}, err
	}
	if len(coldOut) > 0 {
		if err := prependColdIdeas(p.ColdIdeasFile(), coldOut); err != nil {
			return UpsertIdeaResult{}, err
		}
	}
	return UpsertIdeaResult{Card: card, Updated: updated, Expired: expiredIDs, Evicted: evictedIDs}, nil
}

// PruneExpiredIdeas enforces TTL expiry and maxActive LRU eviction without adding a card.
func PruneExpiredIdeas(p Paths, now time.Time, maxActive, ttlDays int) ([]string, []string, error) {
	if maxActive <= 0 {
		maxActive = DefaultMaxActiveIdeas
	}
	if ttlDays <= 0 {
		ttlDays = DefaultIdeaTTLDays
	}
	hot, err := ReadIdeas(p.IdeasFile())
	if err != nil || len(hot) == 0 {
		return nil, nil, err
	}
	today := now.Format("2006-01-02")
	hot, coldOut, expiredIDs := expireIdeas(hot, "", now, ttlDays)
	hot, evicted, evictedIDs := evictSurplusIdeas(hot, "", maxActive, today)
	coldOut = append(coldOut, evicted...)
	if len(coldOut) == 0 {
		return nil, nil, nil
	}
	if err := WriteIdeas(p.IdeasFile(), hot, false); err != nil {
		return nil, nil, err
	}
	if err := prependColdIdeas(p.ColdIdeasFile(), coldOut); err != nil {
		return nil, nil, err
	}
	return expiredIDs, evictedIDs, nil
}

// IdeaPatch describes optional fields to update in place on an active trigger card.
type IdeaPatch struct {
	Project *string
	When    *string
	What    *string
	Source  *string
}

// UpdateIdea updates an existing active card in projects/ideas.md in place without
// altering created, last_matched, or matched_count.
func UpdateIdea(p Paths, id string, patch IdeaPatch) (IdeaCard, bool, error) {
	targetID := strings.TrimSpace(strings.ToLower(id))
	if targetID == "" {
		return IdeaCard{}, false, errors.New("idea card id is empty")
	}
	hot, err := ReadIdeas(p.IdeasFile())
	if err != nil || len(hot) == 0 {
		return IdeaCard{}, false, err
	}
	for i := range hot {
		if hot[i].ID != targetID {
			continue
		}
		if patch.Project != nil {
			proj := singleLine(*patch.Project)
			if proj != "" && !SafeProjectName(proj) {
				return IdeaCard{}, false, errors.New("invalid project name")
			}
			hot[i].Project = proj
		}
		if patch.When != nil {
			when := singleLine(*patch.When)
			if when == "" {
				return IdeaCard{}, false, errors.New("idea card when cannot be empty")
			}
			hot[i].When = when
		}
		if patch.What != nil {
			what := singleLine(*patch.What)
			if what == "" {
				return IdeaCard{}, false, errors.New("idea card what cannot be empty")
			}
			hot[i].What = what
		}
		if patch.Source != nil {
			hot[i].Source = singleLine(*patch.Source)
		}
		if err := WriteIdeas(p.IdeasFile(), hot, false); err != nil {
			return IdeaCard{}, false, err
		}
		return hot[i], true, nil
	}
	return IdeaCard{}, false, nil
}

// RetireIdea moves one active card by id to projects/ideas-cold.md with the given status.
func RetireIdea(p Paths, id, status string, now time.Time) (bool, error) {
	hot, err := ReadIdeas(p.IdeasFile())
	if err != nil || len(hot) == 0 {
		return false, err
	}
	if strings.TrimSpace(status) == "" {
		status = "graduated"
	}
	today := now.Format("2006-01-02")
	var kept, retired []IdeaCard
	for _, c := range hot {
		if c.ID == id {
			c.Status = status
			c.RetiredAt = today
			retired = append(retired, c)
			continue
		}
		kept = append(kept, c)
	}
	if len(retired) == 0 {
		return false, nil
	}
	if err := WriteIdeas(p.IdeasFile(), kept, false); err != nil {
		return false, err
	}
	if err := prependColdIdeas(p.ColdIdeasFile(), retired); err != nil {
		return false, err
	}
	return true, nil
}

func normalizeIdeaCard(card IdeaCard, today string) IdeaCard {
	id := strings.ToLower(singleLine(card.ID))
	if !SafeID(id) {
		id = NewID(id)
	}
	card.ID = id
	card.Project = singleLine(card.Project)
	if card.Project != "" && !SafeProjectName(card.Project) {
		card.Project = ""
	}
	card.When = singleLine(card.When)
	card.What = singleLine(card.What)
	card.Source = singleLine(card.Source)
	if card.Created == "" {
		card.Created = today
	}
	if card.LastMatched == "" {
		card.LastMatched = today
	}
	return card
}

func mergeUpsertIdea(hot []IdeaCard, incoming IdeaCard, today string) ([]IdeaCard, IdeaCard, bool) {
	var rest []IdeaCard
	updated := false
	for _, existing := range hot {
		if existing.ID == incoming.ID {
			if existing.Created != "" {
				incoming.Created = existing.Created
			}
			incoming.MatchedCount = existing.MatchedCount
			incoming.LastMatched = today
			updated = true
			continue
		}
		rest = append(rest, existing)
	}
	return append([]IdeaCard{incoming}, rest...), incoming, updated
}

func expireIdeas(hot []IdeaCard, protectID string, now time.Time, ttlDays int) ([]IdeaCard, []IdeaCard, []string) {
	cutoff := now.AddDate(0, 0, -ttlDays)
	today := now.Format("2006-01-02")
	var kept, expired []IdeaCard
	var ids []string
	for _, c := range hot {
		if c.ID != protectID && isIdeaExpired(c, cutoff) {
			c.Status = "expired"
			c.RetiredAt = today
			expired = append(expired, c)
			ids = append(ids, c.ID)
			continue
		}
		kept = append(kept, c)
	}
	return kept, expired, ids
}

func isIdeaExpired(c IdeaCard, cutoff time.Time) bool {
	ts, ok := ideaActivityTime(c)
	return ok && ts.Before(cutoff)
}

func ideaActivityTime(c IdeaCard) (time.Time, bool) {
	latest, ok := parseIdeaDate(c.LastMatched)
	created, okC := parseIdeaDate(c.Created)
	if !ok {
		return created, okC
	}
	if okC && created.After(latest) {
		return created, true
	}
	return latest, true
}

func parseIdeaDate(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
		return t, true
	}
	return ParseTimestamp(raw)
}

func evictSurplusIdeas(hot []IdeaCard, protectID string, maxActive int, today string) ([]IdeaCard, []IdeaCard, []string) {
	if len(hot) <= maxActive {
		return hot, nil, nil
	}
	type ranked struct {
		idx      int
		activity time.Time
		created  time.Time
		matched  int
	}
	candidates := make([]ranked, 0, len(hot))
	for i, c := range hot {
		if c.ID == protectID {
			continue
		}
		act, _ := ideaActivityTime(c)
		cre, _ := parseIdeaDate(c.Created)
		candidates = append(candidates, ranked{idx: i, activity: act, created: cre, matched: c.MatchedCount})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].activity.Equal(candidates[j].activity) {
			return candidates[i].activity.Before(candidates[j].activity)
		}
		if !candidates[i].created.Equal(candidates[j].created) {
			return candidates[i].created.Before(candidates[j].created)
		}
		if candidates[i].matched != candidates[j].matched {
			return candidates[i].matched < candidates[j].matched
		}
		return candidates[i].idx > candidates[j].idx
	})
	drop := map[int]bool{}
	need := len(hot) - maxActive
	for i := 0; i < need && i < len(candidates); i++ {
		drop[candidates[i].idx] = true
	}
	var kept, evicted []IdeaCard
	var ids []string
	for i, c := range hot {
		if drop[i] {
			c.Status = "evicted"
			c.RetiredAt = today
			evicted = append(evicted, c)
			ids = append(ids, c.ID)
			continue
		}
		kept = append(kept, c)
	}
	return kept, evicted, ids
}

func prependColdIdeas(path string, added []IdeaCard) error {
	existing, err := ReadIdeas(path)
	if err != nil {
		return err
	}
	combined := append(append([]IdeaCard(nil), added...), existing...)
	return WriteIdeas(path, combined, true)
}
