package runner

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func projectArtifactRelPath(localPath, wsRoot string) (string, bool) {
	if wsRoot == "" || !isPathInsideDir(localPath, wsRoot) {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(wsRoot), filepath.Clean(localPath))
	if err != nil {
		return "", false
	}
	slash := filepath.ToSlash(rel)
	if !strings.HasPrefix(slash, "projects/") {
		return "", false
	}
	parts := strings.Split(slash, "/")
	if len(parts) < 4 || parts[2] != "artifacts" {
		return "", false
	}
	return slash, true
}

// mergeSessionArtifacts binds newly written projects/*/artifacts/** files to
// the current session (newest first) while pruning any deleted paths.
func mergeSessionArtifacts(existing, writtenPaths []string, wsRoot string) []string {
	if wsRoot == "" {
		return existing
	}
	seen := make(map[string]struct{}, len(existing)+len(writtenPaths))
	out := make([]string, 0, len(existing)+len(writtenPaths))
	addIfLive := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(wsRoot, filepath.FromSlash(p))
		}
		p = filepath.Clean(p)
		rel, ok := projectArtifactRelPath(p, wsRoot)
		if !ok {
			return
		}
		if _, dup := seen[rel]; dup {
			return
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return
		}
		seen[rel] = struct{}{}
		out = append(out, rel)
	}
	for i := len(writtenPaths) - 1; i >= 0; i-- {
		addIfLive(writtenPaths[i])
	}
	for _, rel := range existing {
		addIfLive(rel)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type sessionArtifactScope struct {
	taskDir  string
	wsRoot   string
	meta     *workspace.Meta
	boundSet map[string]bool
	cutoff   time.Time
}

func newSessionArtifactScope(taskDir, wsRoot string, meta *workspace.Meta, roundStart time.Time) *sessionArtifactScope {
	meta.Artifacts = mergeSessionArtifacts(meta.Artifacts, nil, wsRoot)
	bound := make(map[string]bool, len(meta.Artifacts))
	for _, rel := range meta.Artifacts {
		bound[rel] = true
	}
	cutoff := time.Time{}
	if !roundStart.IsZero() {
		cutoff = roundStart.Add(-diskScanMtimeSlack)
	}
	return &sessionArtifactScope{
		taskDir:  taskDir,
		wsRoot:   wsRoot,
		meta:     meta,
		boundSet: bound,
		cutoff:   cutoff,
	}
}

func (s *sessionArtifactScope) allowEntry(entry artifactEntry) bool {
	for _, l := range entry.links {
		if s.allowTarget(l) {
			return true
		}
	}
	return false
}

func (s *sessionArtifactScope) allowTarget(target string) bool {
	if !isDeliverableTarget(target, s.taskDir, s.wsRoot) {
		return false
	}
	localPath, ok := resolveArtifactLocalPath(target, s.taskDir, s.wsRoot)
	if !ok {
		return true
	}
	rel, isProjArt := projectArtifactRelPath(localPath, s.wsRoot)
	if !isProjArt {
		return true
	}
	if s.boundSet[rel] {
		return true
	}
	if !s.cutoff.IsZero() {
		if info, err := os.Stat(localPath); err == nil && !info.IsDir() && !info.ModTime().Before(s.cutoff) {
			s.bindRel(rel)
			return true
		}
	}
	return false
}

func (s *sessionArtifactScope) bindEntryLinks(entry artifactEntry) {
	for _, l := range entry.links {
		if localPath, ok := resolveArtifactLocalPath(l, s.taskDir, s.wsRoot); ok {
			if rel, isProjArt := projectArtifactRelPath(localPath, s.wsRoot); isProjArt {
				s.bindRel(rel)
			}
		}
	}
}

func (s *sessionArtifactScope) bindRel(rel string) {
	if s.boundSet[rel] {
		return
	}
	s.boundSet[rel] = true
	s.meta.Artifacts = mergeSessionArtifacts(s.meta.Artifacts, []string{rel}, s.wsRoot)
}
