package importer

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func discoverCodexProjects(home string) []rawCandidate {
	if home == "" {
		return nil
	}
	codexDir := filepath.Join(home, ".codex")
	var out []rawCandidate
	out = append(out, parseCodexGlobalState(filepath.Join(codexDir, ".codex-global-state.json"))...)
	out = append(out, parseCodexConfigTOML(filepath.Join(codexDir, "config.toml"))...)
	return out
}

func parseCodexGlobalState(path string) []rawCandidate {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var state map[string]json.RawMessage
	if json.Unmarshal(data, &state) != nil {
		return nil
	}
	var out []rawCandidate
	for key, val := range state {
		if !isCodexWorkspaceKey(key) {
			continue
		}
		for _, p := range extractJSONPaths(val) {
			out = append(out, rawCandidate{path: p, source: "codex"})
		}
	}
	return out
}

func isCodexWorkspaceKey(key string) bool {
	if key == "local-projects" || key == "electron-saved-workspace-roots" || key == "active-workspace-roots" {
		return true
	}
	return strings.Contains(key, ":electron-saved-workspace-roots:") || strings.Contains(key, ":active-workspace-roots:")
}

func extractJSONPaths(raw json.RawMessage) []string {
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var objs []map[string]any
	if json.Unmarshal(raw, &objs) == nil {
		return collectObjectPaths(objs)
	}
	var byID map[string]map[string]any
	if json.Unmarshal(raw, &byID) == nil {
		vals := make([]map[string]any, 0, len(byID))
		for _, obj := range byID {
			vals = append(vals, obj)
		}
		return collectObjectPaths(vals)
	}
	return nil
}

func collectObjectPaths(objs []map[string]any) []string {
	var out []string
	for _, obj := range objs {
		for _, field := range []string{"path", "root", "cwd", "dir"} {
			if s, ok := obj[field].(string); ok && filepath.IsAbs(s) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

func parseCodexConfigTOML(path string) []rawCandidate {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []rawCandidate
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "[projects.") || !strings.HasSuffix(trimmed, "]") {
			continue
		}
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[projects."), "]"))
		if unquoted, err := strconv.Unquote(inner); err == nil && filepath.IsAbs(unquoted) {
			out = append(out, rawCandidate{path: unquoted, source: "codex"})
		}
	}
	return out
}

func editorStoragePath(home, appName string) string {
	if home == "" {
		return ""
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", appName, "User", "globalStorage", "storage.json")
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, appName, "User", "globalStorage", "storage.json")
		}
		return filepath.Join(home, "AppData", "Roaming", appName, "User", "globalStorage", "storage.json")
	default:
		return filepath.Join(home, ".config", appName, "User", "globalStorage", "storage.json")
	}
}

func discoverEditorProjects(storagePath, source string) []rawCandidate {
	if storagePath == "" {
		return nil
	}
	data, err := os.ReadFile(storagePath)
	if err != nil {
		return nil
	}
	var parsed struct {
		OpenedPathsList struct {
			Entries []struct {
				FolderURI string `json:"folderUri"`
			} `json:"entries"`
			Workspaces3 []any `json:"workspaces3"`
		} `json:"openedPathsList"`
	}
	if json.Unmarshal(data, &parsed) != nil {
		return nil
	}
	var out []rawCandidate
	for _, entry := range parsed.OpenedPathsList.Entries {
		if dir := fileURIToPath(entry.FolderURI); dir != "" {
			out = append(out, rawCandidate{path: dir, source: source})
		}
	}
	for _, raw := range parsed.OpenedPathsList.Workspaces3 {
		if uri, ok := raw.(string); ok {
			if dir := fileURIToPath(uri); dir != "" {
				out = append(out, rawCandidate{path: dir, source: source})
			}
		}
	}
	return out
}

func fileURIToPath(raw string) string {
	if !strings.HasPrefix(raw, "file://") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Path == "" {
		return ""
	}
	path := u.Path
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	return filepath.FromSlash(path)
}

func scanGitRepos(root string, maxDepth int) []rawCandidate {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	var out []rawCandidate
	walkGitRepos(absRoot, 0, maxDepth, &out)
	return out
}

func walkGitRepos(dir string, depth, maxDepth int, out *[]rawCandidate) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		*out = append(*out, rawCandidate{path: dir, source: "git"})
		return
	}
	if depth >= maxDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" {
			continue
		}
		walkGitRepos(filepath.Join(dir, entry.Name()), depth+1, maxDepth, out)
	}
}
