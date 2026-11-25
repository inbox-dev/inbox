// Package capabilities publishes user-selected Skills and MCP registrations to
// each executor's native global configuration. Sync is deliberately explicit:
// starting an engine is the boundary at which these user choices take effect.
package capabilities

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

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

const begin = "# BEGIN INBOX MANAGED MCP\n"
const end = "# END INBOX MANAGED MCP\n"
const legacyBegin = "# BEGIN BOX MANAGED MCP\n"
const legacyEnd = "# END BOX MANAGED MCP\n"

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
		if err := readJSON(filepath.Join(p.Root, ".state", "native-"+engine+".json"), &prior); err != nil {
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
	defer guard.Close()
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
	statePath := filepath.Join(p.Root, ".state", "native-"+engine+".json")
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

func loadRegistry(path string) (map[string]registryEntry, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]registryEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("MCP registry must be a JSON object")
	}
	out := make(map[string]registryEntry, len(entries))
	for name, data := range entries {
		if !nameRE.MatchString(name) {
			return nil, fmt.Errorf("unsafe MCP name %q", name)
		}
		var original map[string]any
		if err := json.Unmarshal(data, &original); err != nil || original == nil {
			return nil, fmt.Errorf("MCP %q must be an object", name)
		}
		for key := range original {
			switch key {
			case "url", "command", "args", "env_vars", "bearer_token_env_var", "startup_timeout_sec", "tool_timeout_sec":
			default:
				return nil, fmt.Errorf("MCP %q has unsupported field %q", name, key)
			}
		}
		var entry registryEntry
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&entry); err != nil {
			return nil, fmt.Errorf("MCP %q: %w", name, err)
		}
		if (entry.URL == "") == (entry.Command == "") {
			return nil, fmt.Errorf("MCP %q needs exactly one URL or command", name)
		}
		if entry.URL != "" && strings.TrimSpace(entry.URL) == "" || entry.Command != "" && strings.TrimSpace(entry.Command) == "" {
			return nil, fmt.Errorf("MCP %q has an empty URL or command", name)
		}
		if entry.URL != "" && (len(entry.Args) > 0 || len(entry.EnvVars) > 0 || entry.StartupTimeoutSec > 0) {
			return nil, fmt.Errorf("MCP %q stdio fields require command", name)
		}
		if entry.Command != "" && entry.BearerTokenEnvVar != "" {
			return nil, fmt.Errorf("MCP %q bearer variable requires URL", name)
		}
		if (original["startup_timeout_sec"] != nil && entry.StartupTimeoutSec <= 0) || (original["tool_timeout_sec"] != nil && entry.ToolTimeoutSec <= 0) {
			return nil, fmt.Errorf("MCP %q timeout must be positive", name)
		}
		seenEnv := map[string]bool{}
		for _, s := range entry.EnvVars {
			if !nameRE.MatchString(s) || seenEnv[s] {
				return nil, fmt.Errorf("MCP %q has invalid environment name", name)
			}
			seenEnv[s] = true
		}
		if entry.BearerTokenEnvVar != "" && !nameRE.MatchString(entry.BearerTokenEnvVar) {
			return nil, fmt.Errorf("MCP %q has invalid bearer variable", name)
		}
		out[name] = entry
	}
	return out, nil
}

func native(entry registryEntry, engine string, enabled bool) (map[string]any, error) {
	out := map[string]any{}
	if entry.URL != "" {
		out["url"] = entry.URL
	} else {
		out["command"] = entry.Command
	}
	if len(entry.Args) > 0 {
		out["args"] = entry.Args
	}
	if engine == "codex" {
		if len(entry.EnvVars) > 0 {
			out["env_vars"] = entry.EnvVars
		}
		if entry.BearerTokenEnvVar != "" {
			out["bearer_token_env_var"] = entry.BearerTokenEnvVar
		}
		if entry.StartupTimeoutSec > 0 {
			out["startup_timeout_sec"] = entry.StartupTimeoutSec
		}
		if entry.ToolTimeoutSec > 0 {
			out["tool_timeout_sec"] = entry.ToolTimeoutSec
		}
	} else {
		if entry.StartupTimeoutSec > 0 || entry.ToolTimeoutSec > 0 {
			return nil, fmt.Errorf("MCP timeout unsupported by %s", engine)
		}
		if len(entry.EnvVars) > 0 {
			env := map[string]any{}
			for _, name := range entry.EnvVars {
				env[name] = "${" + name + "}"
			}
			out["env"] = env
		}
		if entry.BearerTokenEnvVar != "" {
			out["headers"] = map[string]any{"Authorization": "Bearer ${" + entry.BearerTokenEnvVar + "}"}
		}
	}
	if engine != "agy" {
		out["enabled"] = enabled
	}
	return out, nil
}

func readJSON(path string, out any) error {
	raw, err := readRegular(path)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: invalid JSON: %w", path, err)
	}
	return nil
}
func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: expected regular file", path)
	}
	return os.ReadFile(path)
}
func unchanged(path string, old []byte) error {
	raw, err := readRegular(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, old) {
		return fmt.Errorf("%s changed during sync", path)
	}
	return nil
}
func backupAndReplace(p workspace.Paths, c fileChange) error {
	if err := unchanged(c.path, c.old); err != nil {
		return err
	}
	if bytes.Equal(c.old, c.next) {
		return nil
	}
	// Native files may include credentials unrelated to Inbox. Their complete
	// backups stay beside the executor's private config, outside the workspace.
	if c.old != nil && !within(filepath.Join(p.Root, ".state"), c.path) {
		dir := filepath.Dir(nativeBackupPath(c.path, c.old))
		if info, err := os.Lstat(dir); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("native backup directory is not a private directory")
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0700); err != nil {
			return err
		}
		bpath := nativeBackupPath(c.path, c.old)
		f, err := os.OpenFile(bpath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			existing, readErr := readRegular(bpath)
			if readErr != nil || !bytes.Equal(existing, c.old) {
				return fmt.Errorf("native backup path conflict")
			}
		} else if err != nil {
			return err
		} else {
			if _, err = f.Write(c.old); err != nil {
				f.Close()
				os.Remove(bpath)
				return err
			}
			if err = f.Sync(); err != nil {
				f.Close()
				os.Remove(bpath)
				return err
			}
			if err = f.Close(); err != nil {
				return err
			}
		}
	}
	return workspace.AtomicWrite(c.path, c.next, 0600)
}
func nativeBackupPath(path string, old []byte) string {
	sum := sha256.Sum256(old)
	return filepath.Join(filepath.Dir(path), ".inbox-backups", fmt.Sprintf("%s.%x.bak", filepath.Base(path), sum[:6]))
}
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func codexLinks(base, root string, selected, previous []string) ([]skillLink, error) {
	have := map[string]bool{}
	for _, name := range selected {
		have[name] = true
	}
	old := map[string]bool{}
	for _, name := range previous {
		old[name] = true
	}
	names := map[string]bool{}
	for name := range have {
		names[name] = true
	}
	for name := range old {
		names[name] = true
	}
	out := []skillLink{}
	for name := range names {
		path, target := filepath.Join(base, name), filepath.Join(root, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			if have[name] {
				out = append(out, skillLink{path: path, target: target})
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return nil, fmt.Errorf("Codex skill %q conflicts with existing path", name)
		}
		actual, err := filepath.EvalSymlinks(path)
		want, e2 := filepath.EvalSymlinks(target)
		if err != nil || e2 != nil {
			return nil, fmt.Errorf("Codex skill %q link is broken", name)
		}
		if actual != want {
			oldTarget, readErr := os.Readlink(path)
			if !have[name] || readErr != nil || !strings.HasSuffix(filepath.ToSlash(actual), "/box/config/skills/"+name) {
				return nil, fmt.Errorf("Codex skill %q conflicts with existing link", name)
			}
			left, e1 := skillDigest(actual)
			right, e2 := skillDigest(want)
			if e1 != nil || e2 != nil || left != right {
				return nil, fmt.Errorf("Codex skill %q differs from legacy link", name)
			}
			out = append(out, skillLink{path: path, target: target, oldTarget: oldTarget})
			continue
		}
		if !have[name] {
			out = append(out, skillLink{path: path, remove: true})
		}
	}
	return out, nil
}
func checkLink(l skillLink) error {
	info, err := os.Lstat(l.path)
	if l.oldTarget != "" {
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return errors.New("legacy skill link changed during sync")
		}
		old, e := os.Readlink(l.path)
		if e != nil || old != l.oldTarget {
			return errors.New("legacy skill target changed during sync")
		}
		return nil
	}
	if l.remove {
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("skill link changed during sync")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("skill path changed during sync")
	}
	return nil
}

func skillDigest(root string) ([32]byte, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, e := filepath.Rel(root, path)
		if e != nil {
			return e
		}
		io.WriteString(h, rel+"\x00")
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, e := os.Readlink(path)
			if e != nil {
				return e
			}
			io.WriteString(h, "link:"+target)
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unsupported skill file: %s", rel)
		}
		file, e := os.Open(path)
		if e != nil {
			return e
		}
		_, e = io.Copy(h, file)
		closeErr := file.Close()
		if e != nil {
			return e
		}
		return closeErr
	})
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, err
}

func agySkills(path, root string, selected, previous []string) (*fileChange, error) {
	old, err := readRegular(path)
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := decodeObject(old, &data); err != nil {
		return nil, err
	}
	entries, err := getArray(data, "entries")
	if err != nil {
		return nil, err
	}
	kept := []any{}
	for _, v := range entries {
		item, ok := v.(map[string]any)
		if !ok || item["path"] != root {
			kept = append(kept, v)
		} else if len(previous) == 0 && len(selected) > 0 && item["include_only"] != nil {
			return nil, fmt.Errorf("agy skill path conflict")
		}
	}
	if len(selected) > 0 {
		kept = append(kept, map[string]any{"path": root, "include_only": selected})
	}
	data["entries"] = kept
	next, _ := json.MarshalIndent(data, "", "  ")
	next = append(next, '\n')
	if bytes.Equal(old, next) {
		return nil, nil
	}
	return &fileChange{path, old, next}, nil
}
func piSkills(path, root string, selected, previous []string) (*fileChange, error) {
	old, err := readRegular(path)
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := decodeObject(old, &data); err != nil {
		return nil, err
	}
	entries, err := getArray(data, "skills")
	if err != nil {
		return nil, err
	}
	managed := map[string]bool{}
	for _, n := range previous {
		managed[filepath.Join(root, n)] = true
	}
	kept := []any{}
	for _, v := range entries {
		if s, ok := v.(string); !ok || !managed[s] {
			kept = append(kept, v)
		}
	}
	for _, n := range selected {
		path := filepath.Join(root, n)
		found := false
		for _, v := range kept {
			if v == path {
				found = true
			}
		}
		if !found {
			kept = append(kept, path)
		}
	}
	data["skills"] = kept
	next, _ := json.MarshalIndent(data, "", "  ")
	next = append(next, '\n')
	if bytes.Equal(old, next) {
		return nil, nil
	}
	return &fileChange{path, old, next}, nil
}
func decodeObject(raw []byte, out *map[string]any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return err
	}
	if *out == nil {
		return errors.New("native config must be object")
	}
	return nil
}
func getArray(m map[string]any, key string) ([]any, error) {
	v, ok := m[key]
	if !ok {
		return []any{}, nil
	}
	a, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array", key)
	}
	return a, nil
}

func jsonMCP(path, engine string, registry map[string]registryEntry, selected []string, previous map[string]map[string]any) (*fileChange, map[string]map[string]any, error) {
	old, err := readRegular(path)
	if err != nil {
		return nil, nil, err
	}
	data := map[string]any{}
	if err := decodeObject(old, &data); err != nil {
		return nil, nil, err
	}
	raw, ok := data["mcpServers"]
	servers := map[string]any{}
	if ok {
		var yes bool
		servers, yes = raw.(map[string]any)
		if !yes {
			return nil, nil, errors.New("mcpServers must be an object")
		}
	}
	enabled := map[string]bool{}
	for _, name := range selected {
		enabled[name] = true
	}
	generated := map[string]map[string]any{}
	names := map[string]bool{}
	for name := range registry {
		names[name] = true
	}
	for name := range previous {
		names[name] = true
	}
	for name := range names {
		entry, registered := registry[name]
		if engine == "agy" && !enabled[name] {
			if _, owned := previous[name]; owned {
				delete(servers, name)
			}
			continue
		}
		if !registered {
			if _, owned := previous[name]; owned {
				delete(servers, name)
			}
			continue
		}
		native, err := native(entry, engine, enabled[name])
		if err != nil {
			return nil, nil, err
		}
		existing, exists := servers[name]
		object := map[string]any{}
		if exists {
			var valid bool
			object, valid = existing.(map[string]any)
			if !valid {
				return nil, nil, fmt.Errorf("MCP %q native registration is not object", name)
			}
		}
		prev, owned := previous[name]
		if exists && !owned && !sameManaged(object, native) {
			return nil, nil, fmt.Errorf("MCP %q conflicts with an existing native registration", name)
		}
		if owned {
			if err := removeManaged(object, prev); err != nil {
				return nil, nil, fmt.Errorf("MCP %q: %w", name, err)
			}
		}
		merge(object, native)
		servers[name] = object
		generated[name] = native
	}
	if engine == "pi" {
		normalized := map[string]string{}
		for name := range servers {
			key := strings.ReplaceAll(name, "-", "_")
			if prev, ok := normalized[key]; ok && prev != name {
				return nil, nil, fmt.Errorf("Pi MCP names %q and %q collide", prev, name)
			}
			normalized[key] = name
		}
	}
	data["mcpServers"] = servers
	next, _ := json.MarshalIndent(data, "", "  ")
	next = append(next, '\n')
	if bytes.Equal(old, next) {
		return nil, generated, nil
	}
	return &fileChange{path, old, next}, generated, nil
}
func sameManaged(existing, native map[string]any) bool {
	for key, v := range native {
		if !equalJSON(existing[key], v) {
			return false
		}
	}
	return true
}
func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}
func removeManaged(existing, previous map[string]any) error {
	for key, old := range previous {
		current, ok := existing[key]
		if !ok {
			continue
		}
		if children, ok := old.(map[string]any); ok {
			object, yes := current.(map[string]any)
			if !yes {
				return fmt.Errorf("managed %q changed", key)
			}
			if err := removeManaged(object, children); err != nil {
				return err
			}
			if len(object) == 0 {
				delete(existing, key)
			}
		} else {
			if !equalJSON(current, old) {
				return fmt.Errorf("managed %q changed", key)
			}
			delete(existing, key)
		}
	}
	return nil
}
func merge(dst, src map[string]any) {
	for key, v := range src {
		if nested, ok := v.(map[string]any); ok {
			existing, yes := dst[key].(map[string]any)
			if !yes {
				existing = map[string]any{}
			}
			merge(existing, nested)
			dst[key] = existing
		} else {
			dst[key] = v
		}
	}
}

func codexMCP(raw string, registry map[string]registryEntry, selected []string, previous map[string]map[string]any) (string, map[string]map[string]any, error) {
	// shortcut: this preserves unrelated TOML byte for byte, but syntax validation
	// is delegated to Codex; add a TOML parser if arbitrary malformed TOML is common.
	extras := map[string][]string{}
	for _, pair := range [][2]string{{begin, end}, {legacyBegin, legacyEnd}} {
		b, e := pair[0], pair[1]
		if strings.Contains(raw, b) || strings.Contains(raw, e) {
			if strings.Count(raw, b) != 1 || strings.Count(raw, e) != 1 {
				return "", nil, errors.New("invalid managed TOML markers")
			}
			start := strings.Index(raw, b)
			finish := strings.Index(raw, e)
			if finish < start {
				return "", nil, errors.New("invalid managed TOML marker order")
			}
			found, err := managedExtras(raw[start+len(b) : finish])
			if err != nil {
				return "", nil, err
			}
			for name, lines := range found {
				extras[name] = append(extras[name], lines...)
			}
			raw = raw[:start] + raw[finish+len(e):]
		}
	}
	selectedSet := map[string]bool{}
	for _, name := range selected {
		selectedSet[name] = true
	}
	registered := map[string]bool{}
	for name := range registry {
		registered[name] = true
	}
	for name := range previous {
		registered[name] = true
	}
	for name, lines := range extras {
		if _, present := registry[name]; len(lines) > 0 && !present {
			return "", nil, fmt.Errorf("MCP %q has custom fields in old managed config; keep it registered or move them explicitly", name)
		}
	}
	for _, line := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "[mcp_servers.") {
			continue
		}
		end := strings.Index(trim, "]")
		if end < 0 {
			continue
		}
		name := strings.Trim(strings.TrimPrefix(trim[1:end], "mcp_servers."), `"'`)
		if registered[name] {
			return "", nil, fmt.Errorf("MCP %q has an unmanaged Codex table", name)
		}
	}
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	sort.Strings(names)
	generated := map[string]map[string]any{}
	var out strings.Builder
	for _, name := range names {
		entry := registry[name]
		native, err := native(entry, "codex", selectedSet[name])
		if err != nil {
			return "", nil, err
		}
		generated[name] = native
		fmt.Fprintf(&out, "[mcp_servers.%s]\n", name)
		keys := make([]string, 0, len(native))
		for key := range native {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Fprintf(&out, "%s = %s\n", key, tomlValue(native[key]))
		}
		for _, line := range extras[name] {
			out.WriteString(line + "\n")
		}
		out.WriteByte('\n')
	}
	result := strings.TrimRight(raw, "\n")
	if out.Len() > 0 {
		if result != "" {
			result += "\n\n"
		}
		result += begin + out.String() + end
	}
	if result != "" && !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result, generated, nil
}

func managedExtras(block string) (map[string][]string, error) {
	extras := map[string][]string{}
	name := ""
	managed := map[string]bool{"url": true, "command": true, "args": true, "env_vars": true,
		"bearer_token_env_var": true, "startup_timeout_sec": true, "tool_timeout_sec": true, "enabled": true}
	for _, line := range strings.Split(block, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			if !strings.HasPrefix(trimmed, "[mcp_servers.") || !strings.HasSuffix(trimmed, "]") {
				return nil, errors.New("nested or unsupported table in managed MCP block")
			}
			name = strings.Trim(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[mcp_servers."), "]"), `"'`)
			if !nameRE.MatchString(name) {
				return nil, errors.New("unsafe name in managed MCP block")
			}
			continue
		}
		if name == "" {
			return nil, errors.New("managed MCP field without table")
		}
		key, value, ok := strings.Cut(trimmed, "=")
		if !ok || strings.TrimSpace(value) == "" {
			return nil, errors.New("invalid managed MCP field")
		}
		key = strings.TrimSpace(key)
		if !nameRE.MatchString(key) {
			return nil, errors.New("invalid managed MCP field name")
		}
		if !managed[key] {
			extras[name] = append(extras[name], line)
		}
	}
	return extras, nil
}
func tomlValue(v any) string {
	switch value := v.(type) {
	case string:
		b, _ := json.Marshal(value)
		return string(b)
	case bool:
		if value {
			return "true"
		}
		return "false"
	case []string:
		parts := []string{}
		for _, s := range value {
			parts = append(parts, tomlValue(s))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case float64:
		return fmt.Sprintf("%g", value)
	default:
		b, _ := json.Marshal(value)
		return string(b)
	}
}
