package capabilities

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// Publication describes the last attempt to publish selected native settings.
// It makes no claim about whether a provider or MCP server is connected.
type Publication struct {
	State   string `json:"state"`
	Updated string `json:"updated,omitempty"`
}

type publicationRecord struct {
	Publication
	Skills      []string `json:"skills"`
	MCP         []string `json:"mcp"`
	Fingerprint string   `json:"fingerprint,omitempty"`
}

func publicationFile(p workspace.Paths, engine string) string {
	return filepath.Join(p.State(), "capabilities-"+engine+".json")
}

func recordPublication(p workspace.Paths, c settings.Config, engine, fingerprint string, syncErr error) error {
	selected := c.Engines[engine]
	record := publicationRecord{
		Publication: Publication{State: "published", Updated: time.Now().UTC().Format(time.RFC3339Nano)},
		Skills:      append([]string{}, selected.Skills...),
		MCP:         append([]string{}, selected.MCP...),
		Fingerprint: fingerprint,
	}
	if syncErr != nil {
		record.State = "failed"
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return workspace.AtomicWrite(publicationFile(p, engine), append(raw, '\n'), 0600)
}

func selectedFingerprint(p workspace.Paths, selected settings.Engine) (string, error) {
	h := sha256.New()
	skillNames := append([]string(nil), selected.Skills...)
	mcpNames := append([]string(nil), selected.MCP...)
	sort.Strings(skillNames)
	sort.Strings(mcpNames)
	for _, name := range skillNames {
		if !nameRE.MatchString(name) {
			return "", fmt.Errorf("invalid skill name")
		}
		sum, err := skillDigest(filepath.Join(p.Root, "settings", "skills", name))
		if err != nil {
			return "", err
		}
		_, _ = io.WriteString(h, "skill\x00"+name+"\x00")
		h.Write(sum[:])
	}
	if len(skillNames) == 0 && len(mcpNames) == 0 {
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	registry, err := loadRegistry(filepath.Join(p.Root, "settings", "mcp.json"))
	if err != nil {
		return "", err
	}
	// Every configured MCP may be emitted as a disabled entry by native sync,
	// so a change to the registry also makes the last publication stale.
	registryJSON, err := json.Marshal(registry)
	if err != nil {
		return "", err
	}
	h.Write(registryJSON)
	for _, name := range mcpNames {
		if !nameRE.MatchString(name) {
			return "", fmt.Errorf("invalid MCP name")
		}
		entry, ok := registry[name]
		if !ok {
			return "", fmt.Errorf("unknown selected MCP")
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return "", err
		}
		_, _ = io.WriteString(h, "mcp\x00"+name+"\x00")
		h.Write(raw)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// PublicationStatus compares the current selections and their definitions
// with the most recent recorded attempt; it never probes native login state.
func PublicationStatus(p workspace.Paths, c settings.Config, engine string) (Publication, error) {
	selected, ok := c.Engines[engine]
	if !ok || (engine != "codex" && engine != "agy" && engine != "pi") {
		return Publication{}, fmt.Errorf("unsupported engine %q", engine)
	}
	if c.NativeConfigMode == "inherit" {
		return Publication{State: "inherited"}, nil
	}
	var record publicationRecord
	if err := readJSON(publicationFile(p, engine), &record); err != nil {
		return Publication{State: "pending"}, err
	}
	if record.State == "" {
		if len(selected.Skills) == 0 && len(selected.MCP) == 0 {
			// No selection or managed publication in an untouched workspace.
			var previous managedState
			if err := readJSON(filepath.Join(p.State(), "native-"+engine+".json"), &previous); err != nil {
				return Publication{}, err
			}
			if len(previous.Skills) == 0 && len(previous.MCP) == 0 {
				return Publication{State: "none"}, nil
			}
		}
		return Publication{State: "pending"}, nil
	}
	if !equalSelections(record.Skills, selected.Skills) || !equalSelections(record.MCP, selected.MCP) {
		return Publication{State: "pending", Updated: record.Updated}, nil
	}
	current, fingerprintErr := selectedFingerprint(p, selected)
	if fingerprintErr != nil || current != record.Fingerprint || current == "" {
		if record.State == "failed" && (fingerprintErr != nil && record.Fingerprint == "" || fingerprintErr == nil && current == record.Fingerprint) {
			return record.Publication, nil
		}
		return Publication{State: "pending", Updated: record.Updated}, nil
	}
	if len(selected.Skills) == 0 && len(selected.MCP) == 0 && record.State == "published" {
		return Publication{State: "none", Updated: record.Updated}, nil
	}
	return record.Publication, nil
}

func equalSelections(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}
