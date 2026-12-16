package runner

import (
	"os"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
)

func sortArtifactEntriesNewestFirst(entries []artifactEntry, taskDir, wsRoot string) ([]artifactEntry, bool) {
	if len(entries) < 2 {
		return entries, false
	}
	type datedSlot struct {
		origPos int
		entry   artifactEntry
		modTime time.Time
	}
	var dated []datedSlot
	for i, entry := range entries {
		if mt, ok := latestArtifactEntryModTime(entry.links, taskDir, wsRoot); ok {
			dated = append(dated, datedSlot{origPos: i, entry: entry, modTime: mt})
		}
	}
	if len(dated) < 2 {
		return entries, false
	}
	sortedDated := make([]datedSlot, len(dated))
	copy(sortedDated, dated)
	sort.SliceStable(sortedDated, func(i, j int) bool {
		return sortedDated[i].modTime.After(sortedDated[j].modTime)
	})
	reordered := false
	for i := range dated {
		if dated[i].origPos != sortedDated[i].origPos {
			reordered = true
			break
		}
	}
	if !reordered {
		return entries, false
	}
	out := make([]artifactEntry, len(entries))
	copy(out, entries)
	for i, slot := range dated {
		out[slot.origPos] = sortedDated[i].entry
	}
	return out, true
}

func latestArtifactEntryModTime(links []string, taskDir, wsRoot string) (time.Time, bool) {
	var latest time.Time
	found := false
	for _, raw := range links {
		target := strings.TrimSpace(strings.Trim(raw, "<>"))
		lower := strings.ToLower(target)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
			continue
		}
		localPath, ok := resolveArtifactLocalPath(target, taskDir, wsRoot)
		if !ok {
			continue
		}
		info, err := os.Stat(localPath)
		if err != nil {
			continue
		}
		if !found || info.ModTime().After(latest) {
			latest = info.ModTime()
			found = true
		}
	}
	return latest, found
}

func renderMergedArtifacts(current, carried []artifactEntry, lang string) string {
	all := make([]artifactEntry, 0, len(current)+len(carried))
	all = append(all, current...)
	all = append(all, carried...)

	visible := all
	var folded []artifactEntry
	if len(all) > maxFlatReceiptArtifacts {
		visible = all[:maxFlatReceiptArtifacts]
		folded = all[maxFlatReceiptArtifacts:]
	}

	var b strings.Builder
	for i, entry := range visible {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(entry.text)
	}
	if len(folded) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("<details>\n<summary>")
		b.WriteString(i18n.Tf(lang, "receipt.artifacts.earlier_summary", len(folded)))
		b.WriteString("</summary>\n\n")
		for i, entry := range folded {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(entry.text)
		}
		b.WriteString("\n\n</details>")
	}
	return b.String()
}
