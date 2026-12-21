package remote

import (
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func buildPreviewURL(baseURL, token, scope, rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return baseURL + "/f/" + token + "/" + scope + "/" + strings.Join(parts, "/")
}

func isExternalLocalHref(cfg settings.Config, href string) bool {
	if strings.HasPrefix(href, "file://") {
		return true
	}
	if prefix := strings.TrimSpace(cfg.ExternalLinkPrefix); prefix != "" && strings.HasPrefix(href, prefix) {
		return true
	}
	return false
}

func resolvePreviewURLForHref(p workspace.Paths, cfg settings.Config, task workspace.Task, href, baseURL, token string) (string, bool) {
	if baseURL == "" || token == "" {
		return "", false
	}
	cleanHref := strings.SplitN(strings.SplitN(href, "#", 2)[0], "?", 2)[0]
	if unescaped, err := url.PathUnescape(cleanHref); err == nil {
		cleanHref = unescaped
	}
	if strings.HasPrefix(cleanHref, "http://") || strings.HasPrefix(cleanHref, "https://") || strings.HasPrefix(cleanHref, "mailto:") || strings.HasPrefix(cleanHref, "#") {
		return "", false
	}
	if strings.HasPrefix(cleanHref, "/projects/") || strings.HasPrefix(cleanHref, "/.inbox/tasks/") {
		rel := strings.TrimPrefix(cleanHref, "/")
		if _, ok := resolvePreviewFile(p, cfg, "ws", rel); ok {
			return buildPreviewURL(baseURL, token, "ws", rel), true
		}
		return "", false
	}
	if strings.HasPrefix(cleanHref, "attachments/") {
		rel := filepath.ToSlash(filepath.Join(".inbox", "tasks", task.ID, cleanHref))
		if _, ok := resolvePreviewFile(p, cfg, "ws", rel); ok {
			return buildPreviewURL(baseURL, token, "ws", rel), true
		}
		return "", false
	}
	absPath := extractExternalLocalPath(cfg, cleanHref)
	if absPath == "" {
		return "", false
	}
	if rel, err := filepath.Rel(p.Root, absPath); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		slashRel := filepath.ToSlash(rel)
		if _, ok := resolvePreviewFile(p, cfg, "ws", slashRel); ok {
			return buildPreviewURL(baseURL, token, "ws", slashRel), true
		}
	}
	return resolveProjectPreviewURL(p, cfg, absPath, baseURL, token)
}

func extractExternalLocalPath(cfg settings.Config, cleanHref string) string {
	if prefix := strings.TrimRight(strings.TrimSpace(cfg.ExternalLinkPrefix), "/"); prefix != "" && strings.HasPrefix(cleanHref, prefix+"/") {
		return strings.TrimPrefix(cleanHref, prefix)
	}
	if strings.HasPrefix(cleanHref, "file://") {
		if u, err := url.Parse(cleanHref); err == nil {
			return u.Path
		}
	}
	return ""
}

func resolveProjectPreviewURL(p workspace.Paths, cfg settings.Config, absPath, baseURL, token string) (string, bool) {
	names := make([]string, 0, len(cfg.Projects))
	for name := range cfg.Projects {
		names = append(names, name)
	}
	// Prefer the most specific (longest) project root when projects nest.
	sort.Slice(names, func(i, j int) bool {
		li, lj := len(cfg.Projects[names[i]]), len(cfg.Projects[names[j]])
		if li != lj {
			return li > lj
		}
		return names[i] < names[j]
	})
	for _, name := range names {
		root := strings.TrimSpace(cfg.Projects[name])
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(root, absPath)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		projRel := name + "/" + filepath.ToSlash(rel)
		if _, ok := resolvePreviewFile(p, cfg, "proj", projRel); ok {
			return buildPreviewURL(baseURL, token, "proj", projRel), true
		}
	}
	return "", false
}
