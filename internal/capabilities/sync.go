// Package capabilities publishes user-selected Skills and MCP registrations to
// each executor's native global configuration. Sync is deliberately explicit:
// starting an engine is the boundary at which these user choices take effect.
package capabilities

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"

	"github.com/inbox-dev/inbox/internal/lock"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type registryEntry struct {
	URL               string   `json:"url,omitempty"`
	Command           string   `json:"command,omitempty"`
	Args              []string `json:"args,omitempty"`
	EnvVars           []string `json:"env_vars,omitempty"`
	BearerTokenEnvVar string   `json:"bearer_token_env_var,omitempty"`
	StartupTimeoutSec float64  `json:"startup_timeout_sec,omitempty"`
	ToolTimeoutSec    float64  `json:"tool_timeout_sec,omitempty"`
}

type managedState struct {
	Skills      []string                  `json:"skills,omitempty"`
	SkillHashes map[string]string         `json:"skill_hashes,omitempty"`
	MCP         map[string]map[string]any `json:"mcp,omitempty"`
	BackupPaths []string                  `json:"backup_paths,omitempty"`
}

type fileChange struct {
	path      string
	old, next []byte
}

type skillLink struct {
	path, target string
	remove       bool
	oldTarget    string
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Sync validates all inputs and file ownership before applying any change.
// Generated authentication refers to an environment variable; full backups of
// pre-existing native configs stay in that executor's private config directory.
func Sync(p workspace.Paths, c settings.Config, engine string) (result error) {
	if c.NativeConfigMode == "inherit" {
		if err := settings.Validate(c); err != nil {
			return err
		}
		if _, ok := c.Engines[engine]; !ok || (engine != "codex" && engine != "agy" && engine != "pi") {
			return fmt.Errorf("unsupported engine %q", engine)
		}
		return nil // Another installation owns native settings; do not publish or clean up.
	}
	fingerprint, _ := selectedFingerprint(p, c.Engines[engine])
	// Record the boundary outcome after any native locks have been released.
	// Publication status is advisory and must not turn a successful native sync
	// into a failed task dispatch.
	defer func() {
		if engine != "codex" && engine != "agy" && engine != "pi" {
			return
		}
		if err := recordPublication(p, c, engine, fingerprint, result); err != nil {
			slog.Warn("capability publication feedback failed", "engine", engine, "error_type", fmt.Sprintf("%T", err))
		}
	}()
	if err := settings.Validate(c); err != nil {
		return err
	}
	selected, ok := c.Engines[engine]
	if !ok || (engine != "codex" && engine != "agy" && engine != "pi") {
		return fmt.Errorf("unsupported engine %q", engine)
	}
	if len(selected.Skills) == 0 && len(selected.MCP) == 0 {
		var prior managedState
		if err := readJSON(filepath.Join(p.State(), "native-"+engine+".json"), &prior); err != nil {
			return err
		}
		if len(prior.Skills) == 0 && len(prior.MCP) == 0 {
			return nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var nativeRoot string
	switch engine {
	case "codex":
		nativeRoot = os.Getenv("CODEX_HOME")
		if nativeRoot == "" {
			nativeRoot = filepath.Join(home, ".codex")
		}
	case "agy":
		nativeRoot = filepath.Join(home, ".gemini", "config")
	case "pi":
		nativeRoot = filepath.Join(home, ".pi", "agent")
	}
	guard, err := lock.Acquire(filepath.Join(nativeRoot, ".inbox-config.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = guard.Close() }()
	ownerPath := filepath.Join(nativeRoot, ".inbox-owner.json")
	var owner struct {
		Workspace string `json:"workspace"`
	}
	if err := readJSON(ownerPath, &owner); err != nil {
		return err
	}
	canonical, err := filepath.Abs(p.Root)
	if err != nil {
		return err
	}
	if owner.Workspace != "" && owner.Workspace != canonical {
		return fmt.Errorf("%s native configuration is managed by another Inbox workspace", engine)
	}
	if owner.Workspace == "" {
		data, _ := json.Marshal(struct {
			Workspace string `json:"workspace"`
		}{canonical})
		if err := workspace.AtomicWrite(ownerPath, append(data, '\n'), 0600); err != nil {
			return err
		}
	}
	return syncLocked(p, selected, engine)
}

func syncLocked(p workspace.Paths, selected settings.Engine, engine string) error {
	registry, err := loadRegistry(filepath.Join(p.Root, "settings", "mcp.json"))
	if err != nil {
		return err
	}
	skillRoot := filepath.Join(p.Root, "settings", "skills")
	for _, name := range selected.Skills {
		if !nameRE.MatchString(name) {
			return fmt.Errorf("invalid skill name %q", name)
		}
		path := filepath.Join(skillRoot, name)
		rootReal, err := filepath.EvalSymlinks(skillRoot)
		if err != nil {
			return fmt.Errorf("skill root: %w", err)
		}
		actual, err := filepath.EvalSymlinks(path)
		if err != nil || !within(rootReal, actual) {
			return fmt.Errorf("skill %q escapes or is missing", name)
		}
		info, err := os.Stat(filepath.Join(path, "SKILL.md"))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("skill %q has no SKILL.md", name)
		}
		realFile, err := filepath.EvalSymlinks(filepath.Join(path, "SKILL.md"))
		if err != nil || !within(rootReal, realFile) {
			return fmt.Errorf("skill %q SKILL.md escapes root", name)
		}
	}
	for _, name := range selected.MCP {
		if _, ok := registry[name]; !ok {
			return fmt.Errorf("unknown MCP %q", name)
		}
	}
	statePath := filepath.Join(p.State(), "native-"+engine+".json")
	var previous managedState
	if err := readJSON(statePath, &previous); err != nil {
		return err
	}
	if previous.MCP == nil {
		previous.MCP = map[string]map[string]any{}
	}
	if len(selected.Skills) == 0 && len(selected.MCP) == 0 && len(previous.Skills) == 0 && len(previous.MCP) == 0 {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	changes := []fileChange{}
	links := []skillLink{}
	next := managedState{Skills: append([]string(nil), selected.Skills...), MCP: map[string]map[string]any{}, SkillHashes: map[string]string{}}
	switch engine {
	case "codex":
		base := filepath.Join(codexHome, "skills")
		if runtime.GOOS == "windows" {
			for _, name := range selected.Skills {
				sum, e := skillDigest(filepath.Join(skillRoot, name))
				if e != nil {
					return e
				}
				next.SkillHashes[name] = fmt.Sprintf("%x", sum)
			}
			if err := checkWindowsSkills(base, skillRoot, selected.Skills, previous.SkillHashes); err != nil {
				return err
			}
		} else {
			links, err = codexLinks(base, skillRoot, selected.Skills, previous.Skills)
			if err != nil {
				return err
			}
		}
		// Keep Codex's existing non-MCP settings byte for byte.
		path := filepath.Join(codexHome, "config.toml")
		old, err := readRegular(path)
		if err != nil {
			return err
		}
		nextRaw, generated, err := codexMCP(string(old), registry, selected.MCP, previous.MCP)
		if err != nil {
			return err
		}
		next.MCP = generated
		if !bytes.Equal(old, []byte(nextRaw)) {
			changes = append(changes, fileChange{path, old, []byte(nextRaw)})
		}
	case "agy", "pi":
		if engine == "agy" {
			path := filepath.Join(home, ".gemini", "config", "skills.json")
			change, err := agySkills(path, skillRoot, selected.Skills, previous.Skills)
			if err != nil {
				return err
			}
			if change != nil {
				changes = append(changes, *change)
			}
		} else {
			path := filepath.Join(home, ".pi", "agent", "settings.json")
			change, err := piSkills(path, skillRoot, selected.Skills, previous.Skills)
			if err != nil {
				return err
			}
			if change != nil {
				changes = append(changes, *change)
			}
		}
		path := filepath.Join(home, ".gemini", "config", "mcp_config.json")
		if engine == "pi" {
			path = filepath.Join(home, ".pi", "agent", "mcp.json")
		}
		change, generated, err := jsonMCP(path, engine, registry, selected.MCP, previous.MCP)
		if err != nil {
			return err
		}
		next.MCP = generated
		if change != nil {
			changes = append(changes, *change)
		}
	}
	paths := map[string]bool{}
	for _, path := range previous.BackupPaths {
		paths[path] = true
	}
	for _, change := range changes {
		if change.old != nil {
			paths[nativeBackupPath(change.path, change.old)] = true
		}
	}
	if runtime.GOOS == "windows" && engine == "codex" {
		for name, hash := range previous.SkillHashes {
			if hash != "" && next.SkillHashes[name] != hash {
				paths[filepath.Join(codexHome, ".inbox-backups", "skills", name+"."+hash[:12]+".bak")] = true
			}
		}
	}
	for path := range paths {
		next.BackupPaths = append(next.BackupPaths, path)
	}
	sort.Strings(next.BackupPaths)
	nextBytes, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	nextBytes = append(nextBytes, '\n')
	stateOld, err := readRegular(statePath)
	if err != nil {
		return err
	}
	stateChange := fileChange{statePath, stateOld, nextBytes}
	// Preflight all targets before the first write, including symlink guards.
	for _, change := range changes {
		if err := unchanged(change.path, change.old); err != nil {
			return err
		}
	}
	if err := unchanged(stateChange.path, stateChange.old); err != nil {
		return err
	}
	for _, link := range links {
		if err := checkLink(link); err != nil {
			return err
		}
	}
	for _, change := range changes {
		if err := backupAndReplace(p, change); err != nil {
			return err
		}
	}
	for _, link := range links {
		if link.remove {
			if err := os.Remove(link.path); err != nil {
				return err
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(link.path), 0700); err != nil {
				return err
			}
			if link.oldTarget != "" {
				if err := os.Remove(link.path); err != nil {
					return err
				}
			}
			if err := os.Symlink(link.target, link.path); err != nil {
				if link.oldTarget != "" {
					_ = os.Symlink(link.oldTarget, link.path)
				}
				return err
			}
		}
	}
	if runtime.GOOS == "windows" && engine == "codex" {
		if err := publishWindowsSkills(filepath.Join(codexHome, "skills"), skillRoot, selected.Skills, previous.SkillHashes); err != nil {
			return err
		}
	}
	if !bytes.Equal(stateChange.old, stateChange.next) {
		if err := backupAndReplace(p, stateChange); err != nil {
			return err
		}
	}
	return nil
}
