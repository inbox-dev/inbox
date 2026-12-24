package workspace

import (
	"errors"
	"strings"
	"time"
)

// UpsertPin inserts or updates a standing pin in pins.md without TTL expiry or eviction.
func UpsertPin(p Paths, card PinCard, now time.Time) (PinCard, bool, error) {
	today := now.Format("2006-01-02")
	card = normalizePinCard(card, today)
	if card.ID == "" {
		return PinCard{}, false, errors.New("pin card id is empty")
	}
	if card.What == "" {
		return PinCard{}, false, errors.New("pin card requires what")
	}
	existing, err := ReadPins(p.PinsFile())
	if err != nil {
		return PinCard{}, false, err
	}
	var rest []PinCard
	updated := false
	for _, c := range existing {
		if c.ID == card.ID {
			if c.Created != "" {
				card.Created = c.Created
			}
			card.MatchedCount = c.MatchedCount
			card.LastMatched = today
			updated = true
			continue
		}
		rest = append(rest, c)
	}
	next := append([]PinCard{card}, rest...)
	if err := WritePins(p.PinsFile(), next); err != nil {
		return PinCard{}, false, err
	}
	return card, updated, nil
}

// UpdatePin updates an existing pin in place without altering created, last_matched, or matched_count.
func UpdatePin(p Paths, id string, patch PinPatch) (PinCard, bool, error) {
	targetID := strings.TrimSpace(strings.ToLower(id))
	if targetID == "" {
		return PinCard{}, false, errors.New("pin card id is empty")
	}
	cards, err := ReadPins(p.PinsFile())
	if err != nil || len(cards) == 0 {
		return PinCard{}, false, err
	}
	for i := range cards {
		if cards[i].ID != targetID {
			continue
		}
		if patch.Scope != nil {
			cards[i].Scope = NormalizePinScope(*patch.Scope)
		}
		if patch.When != nil {
			cards[i].When = singleLine(*patch.When)
		}
		if patch.What != nil {
			what := singleLine(*patch.What)
			if what == "" {
				return PinCard{}, false, errors.New("pin card what cannot be empty")
			}
			cards[i].What = what
		}
		if patch.Source != nil {
			cards[i].Source = singleLine(*patch.Source)
		}
		if err := WritePins(p.PinsFile(), cards); err != nil {
			return PinCard{}, false, err
		}
		return cards[i], true, nil
	}
	return PinCard{}, false, nil
}

// RemovePin removes a pin by id, hiding pins.md automatically when none remain.
func RemovePin(p Paths, id string) (bool, error) {
	targetID := strings.TrimSpace(strings.ToLower(id))
	cards, err := ReadPins(p.PinsFile())
	if err != nil || len(cards) == 0 {
		return false, err
	}
	var kept []PinCard
	removed := false
	for _, c := range cards {
		if c.ID == targetID {
			removed = true
			continue
		}
		kept = append(kept, c)
	}
	if !removed {
		return false, nil
	}
	return true, WritePins(p.PinsFile(), kept)
}

// RecordPinMatches increments matched_count and refreshes last_matched for matched pins.
func RecordPinMatches(p Paths, ids []string, now time.Time) ([]PinCard, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	pins, err := ReadPins(p.PinsFile())
	if err != nil || len(pins) == 0 {
		return nil, err
	}
	index := make(map[string]int, len(pins))
	for i, c := range pins {
		index[c.ID] = i
	}
	today := now.Format("2006-01-02")
	seen := map[string]bool{}
	var matched []PinCard
	for _, raw := range ids {
		id := strings.TrimSpace(strings.ToLower(raw))
		if id == "" || seen[id] {
			continue
		}
		pos, ok := index[id]
		if !ok {
			continue
		}
		seen[id] = true
		pins[pos].MatchedCount++
		pins[pos].LastMatched = today
		matched = append(matched, pins[pos])
		if len(matched) >= MaxMatchedPinsPerTask {
			break
		}
	}
	if len(matched) == 0 {
		return nil, nil
	}
	if err := WritePins(p.PinsFile(), pins); err != nil {
		return nil, err
	}
	return matched, nil
}

func normalizePinCard(card PinCard, today string) PinCard {
	id := strings.ToLower(singleLine(card.ID))
	if !SafeID(id) {
		id = NewID(id)
	}
	card.ID = id
	card.Scope = NormalizePinScope(card.Scope)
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
