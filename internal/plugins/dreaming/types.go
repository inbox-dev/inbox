// Package dreaming implements the bundled Dreaming plugin in pure Go:
// deterministic incremental collection, knowledge budget/link validation,
// read-only artifact auditing with optional soft archiving, and atomic state commits.
package dreaming

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	ID                  = "dreaming"
	LegacyAlias         = "knowledge"
	MaintenanceSchedule = "dreaming-nightly"
	LegacySchedule      = "knowledge-maintenance"
)

// Budgets defines the deterministic size, TTL, and nightly batch limits.
type Budgets struct {
	IndexMaxChars            int `json:"index_max_chars"`
	ReadmeMaxChars           int `json:"readme_max_chars"`
	TopicMaxChars            int `json:"topic_max_chars"`
	SingleFileSplitThreshold int `json:"single_file_split_threshold_chars"`
	ActiveTTLDays            int `json:"active_ttl_days"`
	SnapshotTTLDays          int `json:"snapshot_ttl_days"`
	ArtifactMaxBytes         int `json:"artifact_max_bytes"`
	ArtifactMaxBundleFiles   int `json:"artifact_max_bundle_files"`
	NightlyMaxItems          int `json:"nightly_max_items"`
	NightlyMaxChars          int `json:"nightly_max_chars"`
}

// Options configures Dreaming paths and budgets for a workspace.
type Options struct {
	KnowledgeRel         string   `json:"knowledge_rel"`
	ArtifactsRel         string   `json:"artifacts_rel"`
	TasksRel             string   `json:"tasks_rel"`
	StateRel             string   `json:"state_rel"`
	LegacyStateRel       string   `json:"legacy_state_rel"`
	ExcludedTaskPrefixes []string `json:"excluded_task_prefixes"`
	ExcludedPlugins      []string `json:"excluded_plugins"`
	Budgets              Budgets  `json:"budgets"`
}

// DefaultOptions returns portable, zero-assumption Dreaming defaults aligned
// with the dual-view workspace layout (.inbox/tasks, .inbox/state, projects/).
func DefaultOptions() Options {
	return Options{
		KnowledgeRel:         "projects",
		ArtifactsRel:         "projects",
		TasksRel:             filepath.Join(".inbox", "tasks"),
		StateRel:             filepath.Join(".inbox", "state", "dreaming-state.json"),
		LegacyStateRel:       filepath.Join(".inbox", "state", "knowledge-nightly.json"),
		ExcludedTaskPrefixes: []string{"knowledge-nightly-", "dreaming-nightly-"},
		ExcludedPlugins:      []string{LegacyAlias, ID},
		Budgets: Budgets{
			IndexMaxChars:            2500,
			ReadmeMaxChars:           5000,
			TopicMaxChars:            6000,
			SingleFileSplitThreshold: 8000,
			ActiveTTLDays:            14,
			SnapshotTTLDays:          30,
			ArtifactMaxBytes:         5 * 1024 * 1024,
			ArtifactMaxBundleFiles:   30,
			NightlyMaxItems:          40,
			NightlyMaxChars:          60000,
		},
	}
}

// State tracks consolidated task digests in .inbox/state/dreaming-state.json.
type State struct {
	Version         int                    `json:"version"`
	Plugin          string                 `json:"plugin"`
	UpdatedAt       string                 `json:"updated_at"`
	BaselineCutoff  string                 `json:"baseline_cutoff"`
	KnowledgeCommit string                 `json:"knowledge_commit"`
	Sources         map[string]SourceState `json:"sources"`
}

type SourceState struct {
	SHA256       string `json:"sha256"`
	LegacySHA256 string `json:"legacy_sha256,omitempty"`
	ProcessedAt  string `json:"processed_at,omitempty"`
	Origin       string `json:"origin,omitempty"`
	Outcome      string `json:"outcome,omitempty"`
}

func joinRegexAlts(values []string, extra ...string) string {
	all := make([]string, 0, len(values)+len(extra))
	for _, v := range values {
		all = append(all, regexp.QuoteMeta(v))
	}
	for _, v := range extra {
		all = append(all, regexp.QuoteMeta(v))
	}
	return strings.Join(all, "|")
}

var (
	sessionBlockRE  = regexp.MustCompile(`(?s)<!--\s*inbox-session:start\s*-->.*?<!--\s*inbox-session:end\s*-->`)
	legacySessionRE = regexp.MustCompile(`(?s)\n## (?:` + joinRegexAlts(i18n.AllValues("receipt.heading.session")) + `)\n.*?(?:\n## (?:` + joinRegexAlts(i18n.AllValues("receipt.heading.reply"), "Your Reply") + `)|\z)`)
	replySectionRE  = regexp.MustCompile(`(?s)\n## (?:` + joinRegexAlts(i18n.AllValues("receipt.heading.reply"), "Your Reply") + `)\b.*`)
	markdownLinkRE  = regexp.MustCompile(`\[[^\]]+\]\(([^)\s]+)\)`)
	legacyPayloadRE = regexp.MustCompile(`vscode://[^/\s]+/open\?payload=([A-Za-z0-9_-]+)`)
	lineSuffixRE    = regexp.MustCompile(`(?::\d+(?:-\d+)?|#L\d+(?:-L\d+)?)$`)
)

func nowISO() string {
	return time.Now().Format(time.RFC3339)
}

func normalizeReceipt(text string) string {
	_, body := workspace.ReadDocument(text)
	body = sessionBlockRE.ReplaceAllString(body, "")
	body = legacySessionRE.ReplaceAllString(body, "")
	body = replySectionRE.ReplaceAllString(body, "")
	lines := strings.Split(body, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "> Box mode:") || strings.HasPrefix(trimmed, "> 状态：已归档") {
			continue
		}
		kept = append(kept, strings.TrimRight(line, " \t\r"))
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func sha256Text(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeJSONFile(path string, payload any) error {
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return workspace.AtomicWrite(path, raw, 0600)
}

func readTextSafe(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func runeTruncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// extractLocalPaths resolves Markdown links targeting local files, supporting
// standard relative paths, file:// URIs, and legacy vscode://file URIs.
func extractLocalPaths(text, sourceDir string) []string {
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}
	for _, m := range markdownLinkRE.FindAllStringSubmatch(text, -1) {
		raw := strings.Trim(m[1], "<>")
		if raw == "" || strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
			continue
		}
		if strings.HasPrefix(raw, "vscode://file/") {
			decoded, err := url.PathUnescape(strings.TrimPrefix(raw, "vscode://file"))
			if err == nil {
				add(filepath.Clean(lineSuffixRE.ReplaceAllString(decoded, "")))
			}
			continue
		}
		if strings.HasPrefix(raw, "file://") {
			u, err := url.Parse(raw)
			if err == nil && (u.Host == "" || u.Host == "localhost") {
				decoded, err := url.PathUnescape(u.Path)
				if err == nil {
					add(filepath.Clean(filepath.FromSlash(lineSuffixRE.ReplaceAllString(decoded, ""))))
				}
			}
			continue
		}
		if strings.Contains(raw, "://") {
			continue
		}
		stripped := lineSuffixRE.ReplaceAllString(raw, "")
		decoded, err := url.PathUnescape(stripped)
		if err != nil || decoded == "" {
			continue
		}
		if filepath.IsAbs(decoded) {
			add(filepath.Clean(decoded))
		} else if sourceDir != "" {
			add(filepath.Clean(filepath.Join(sourceDir, filepath.FromSlash(decoded))))
		}
	}
	for _, m := range legacyPayloadRE.FindAllStringSubmatch(text, -1) {
		b64 := m[1]
		if rem := len(b64) % 4; rem != 0 {
			b64 += strings.Repeat("=", 4-rem)
		}
		decodedBytes, err := base64.URLEncoding.DecodeString(b64)
		if err != nil {
			continue
		}
		var obj struct {
			Target string `json:"target"`
		}
		if json.Unmarshal(decodedBytes, &obj) == nil && strings.HasPrefix(obj.Target, "vscode://file/") {
			decoded, err := url.PathUnescape(strings.TrimPrefix(obj.Target, "vscode://file"))
			if err == nil {
				add(filepath.Clean(lineSuffixRE.ReplaceAllString(decoded, "")))
			}
		}
	}
	return paths
}
