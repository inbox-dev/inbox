package runner

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

var peerMention = regexp.MustCompile(`(?i)(^|[^\w.@])@([a-z0-9]+(?:-[a-z0-9]+)*)`)
var peerLocalPath = regexp.MustCompile("(?:vscode://file|file://)?(/[^\\s<>)\\]\\\"']+)")
var peerLineSuffix = regexp.MustCompile(`:[0-9]+$`)
var peerOldDate = regexp.MustCompile(`^[0-9]{4}-`)

// authorizedPeerIDs recognizes only task references in the user's own request
// or replies. A shown title must identify exactly one task.
func authorizedPeerIDs(text, selfID string, tasks []workspace.Task) map[string]bool {
	candidates := map[string]bool{}
	for _, match := range peerMention.FindAllStringSubmatch(text, -1) {
		candidates[strings.ToLower(match[2])] = true
	}
	byID := map[string]workspace.Task{}
	byName := map[string][]string{}
	roots := map[string]bool{}
	for _, task := range tasks {
		byID[strings.ToLower(task.ID)] = task
		if task.Path != "" {
			roots[filepath.Dir(filepath.Dir(task.Path))] = true
		}
		seenNames := map[string]bool{}
		for _, name := range []string{task.Meta.Title, peerOldDate.ReplaceAllString(task.ID, "")} {
			name = strings.ToLower(strings.TrimSpace(name))
			if name != "" && name != strings.ToLower(task.ID) && !seenNames[name] {
				byName[name] = append(byName[name], task.ID)
				seenNames[name] = true
			}
		}
	}
	authorized := map[string]bool{}
	for _, match := range peerLocalPath.FindAllStringSubmatch(text, -1) {
		path, err := url.PathUnescape(match[1])
		if err != nil {
			continue
		}
		path = peerLineSuffix.ReplaceAllString(path, "")
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		for root := range roots {
			rel, err := filepath.Rel(root, path)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			for _, task := range tasks {
				if task.ID == selfID || filepath.Dir(filepath.Dir(task.Path)) != root {
					continue
				}
				taskPath, err := filepath.EvalSymlinks(task.Path)
				if err == nil && (resolved == taskPath || strings.HasPrefix(resolved, taskPath+string(filepath.Separator))) {
					authorized[task.ID] = true
				}
			}
		}
	}
	for name := range candidates {
		if task, ok := byID[name]; ok {
			if task.ID != selfID {
				authorized[task.ID] = true
			}
			continue
		}
		if ids := byName[name]; len(ids) == 1 && ids[0] != selfID {
			authorized[ids[0]] = true
		}
	}
	return authorized
}
