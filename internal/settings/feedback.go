package settings

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
)

// ConfigDigest identifies settings without publishing values (or credentials).
func ConfigDigest(c Config) string {
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ConfigSourceHash lets status distinguish a later edit from an acknowledged one,
// including malformed JSON that cannot be decoded as Config.
func ConfigSourceHash(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return sourceHash(raw)
}

func sourceHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ChangedKeys reports leaf paths only, so status and logs never copy config values.
func ChangedKeys(old, next Config) []string {
	object := func(c Config) map[string]any {
		raw, _ := json.Marshal(c)
		var v map[string]any
		_ = json.Unmarshal(raw, &v)
		return v
	}
	keys := []string{}
	var walk func(string, any, any)
	walk = func(prefix string, a, b any) {
		if reflect.DeepEqual(a, b) {
			return
		}
		am, aok := a.(map[string]any)
		bm, bok := b.(map[string]any)
		if aok && bok {
			seen := map[string]bool{}
			for key := range am {
				seen[key] = true
			}
			for key := range bm {
				seen[key] = true
			}
			for key := range seen {
				path := key
				if prefix != "" {
					path = prefix + "." + key
				}
				walk(path, am[key], bm[key])
			}
			return
		}
		keys = append(keys, prefix)
	}
	walk("", object(old), object(next))
	sort.Strings(keys)
	return keys
}

// ChangeMessage describes the actual boundary of a setting, not just a save.
func ChangeMessage(language, key string) string {
	switch {
	case key == "native_config_mode":
		return i18n.T(language, "settings.change.native_config_mode")
	case key == "codex_sandbox":
		return i18n.T(language, "settings.change.codex_sandbox")
	case key == "default_executor" || strings.HasPrefix(key, "engines.") && (strings.HasSuffix(key, ".model") || strings.HasSuffix(key, ".reasoning_effort")):
		return i18n.T(language, "settings.change.default_model")
	case strings.HasPrefix(key, "engines.") && (strings.HasSuffix(key, ".skills") || strings.HasSuffix(key, ".mcp")):
		return i18n.T(language, "settings.change.capabilities")
	case key == "unattended":
		return i18n.T(language, "settings.change.unattended")
	case key == "mode":
		return i18n.T(language, "settings.change.mode")
	case key == "language":
		return i18n.T(language, "settings.change.language")
	case key == "default_project" || key == "auto_classify":
		return i18n.T(language, "settings.change.project_routing")
	case key == "review_seconds":
		return i18n.T(language, "settings.change.review_seconds")
	case key == "scratch_days":
		return i18n.T(language, "settings.change.scratch_days")
	case strings.HasPrefix(key, "plugins."):
		return i18n.T(language, "settings.change.plugins")
	case strings.HasPrefix(key, "subtask.") || key == "subtask":
		return i18n.T(language, "settings.change.subtask")
	case strings.HasPrefix(key, "session_warning.") || key == "session_warning":
		return i18n.T(language, "settings.change.session_warning")
	case strings.HasPrefix(key, "notification"):
		return i18n.T(language, "settings.change.notifications")
	case strings.HasPrefix(key, "projects.") || strings.HasPrefix(key, "engines."):
		return i18n.T(language, "settings.change.targets")
	default:
		return i18n.T(language, "settings.change.default")
	}
}

func ChangeSummary(language string, keys []string) string {
	parts := []string{}
	seen := map[string]bool{}
	for _, key := range keys {
		message := ChangeMessage(language, key)
		if !seen[message] {
			parts = append(parts, message)
			seen[message] = true
		}
	}
	return strings.Join(parts, "\n")
}

type ConfigStatus struct {
	State      string   `json:"state"`
	Updated    string   `json:"updated"`
	Keys       []string `json:"keys"`
	Message    string   `json:"message"`
	Digest     string   `json:"digest,omitempty"`
	SourceHash string   `json:"source_hash,omitempty"`
}
