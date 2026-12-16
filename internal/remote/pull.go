package remote

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var wrappableTextExts = map[string]string{
	".log": "text", ".txt": "text", ".go": "go", ".py": "python",
	".ts": "ts", ".tsx": "tsx", ".js": "js", ".jsx": "jsx",
	".json": "json", ".yaml": "yaml", ".yml": "yaml", ".toml": "toml",
	".sh": "sh", ".sql": "sql", ".css": "css", ".html": "html",
}

const maxWrapTextBytes = 512 * 1024

func defaultPullTemplate(mode string) string {
	var b strings.Builder
	b.WriteString("# Pull to Cloud\n\n")
	if mode == "checkbox" {
		b.WriteString(pullCheckboxBlock)
		b.WriteString("\n")
	}
	b.WriteString("<!-- Write workspace paths below (one per line) to copy them into matching folders here:\n")
	b.WriteString("projects/inbox/knowledge/README.md\n")
	b.WriteString("tasks/<task-id>/chat.md\n")
	b.WriteString("tasks/<task-id>/progress.log\n")
	b.WriteString("-->\n")
	return b.String()
}

func syncPullDoc(p workspace.Paths, remoteDir string, cfg settings.Config, st *syncState, now int64) error {
	mode := cfg.Remote.EffectiveSubmitMode()
	pullPath := filepath.Join(remoteDir, "pull.md")
	raw, err := os.ReadFile(pullPath)
	if errors.Is(err, os.ErrNotExist) {
		doc := defaultPullTemplate(mode)
		if writeErr := workspace.AtomicWrite(pullPath, []byte(doc), 0600); writeErr != nil {
			return writeErr
		}
		st.Pull = fileRecord{RelPath: "pull.md", RemoteHash: hashString(doc), LastWrittenAt: now}
		return nil
	}
	if err != nil {
		return err
	}
	curHash := hashBytes(raw)
	if curHash == st.Pull.RemoteHash || curHash == st.Pull.TakenHash {
		return nil
	}
	text := normalizeNewlines(string(raw))
	if mode == "checkbox" && !checkedControls(text)["pull"] {
		return nil
	}
	if mode != "checkbox" && !isQuietFile(pullPath, cfg.Remote.EffectiveQuietSeconds(), now) {
		return nil
	}
	requests := parsePullRequests(text)
	if len(requests) == 0 {
		return nil
	}
	results := executePullRequests(p, remoteDir, requests, cfg, st, now)
	nextDoc := renderPullResult(mode, results)
	if err := workspace.AtomicWrite(pullPath, []byte(nextDoc), 0600); err != nil {
		return err
	}
	st.Pull = fileRecord{RelPath: "pull.md", RemoteHash: hashString(nextDoc), TakenHash: curHash, LastWrittenAt: now}
	return nil
}

func parsePullRequests(text string) []string {
	if idx := strings.Index(text, "\n## Pulled"); idx >= 0 {
		text = text[:idx]
	}
	cleaned := htmlCommentRE.ReplaceAllString(text, "")
	var out []string
	for _, line := range strings.Split(cleaned, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || checkboxLineRE.MatchString(trimmed) {
			continue
		}
		trimmed = strings.Trim(strings.TrimLeft(trimmed, "-* "), "`")
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func executePullRequests(p workspace.Paths, remoteDir string, reqs []string, cfg settings.Config, st *syncState, now int64) []string {
	maxBytes := int64(cfg.Remote.EffectiveMaxArtifactKB()) * 1024 * 4
	var results []string
	for _, req := range reqs {
		localPath, remoteRel, err := resolvePullPath(p, req)
		if err != nil {
			results = append(results, fmt.Sprintf("- `%s` — %v", req, err))
			continue
		}
		pulledRel, size, err := copyPulledFile(p, localPath, remoteDir, remoteRel, maxBytes, st, now)
		if err != nil {
			results = append(results, fmt.Sprintf("- `%s` — %v", req, err))
			continue
		}
		results = append(results, fmt.Sprintf("- [%s](%s) (%d KB)", pulledRel, pulledRel, max(1, size/1024)))
	}
	return results
}

func resolvePullPath(p workspace.Paths, raw string) (string, string, error) {
	rel := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "/")
	cleaned := filepath.ToSlash(filepath.Clean(rel))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", "", errors.New("path must stay inside workspace")
	}
	if strings.HasPrefix(cleaned, ".inbox/state") || strings.HasPrefix(cleaned, ".inbox/queue") || cleaned == "settings/config.json" {
		return "", "", errors.New("runtime and config files cannot be pulled")
	}
	if strings.HasPrefix(cleaned, "tasks/") {
		parts := strings.SplitN(strings.TrimPrefix(cleaned, "tasks/"), "/", 2)
		if len(parts) != 2 || !workspace.SafeID(parts[0]) {
			return "", "", errors.New("invalid task path")
		}
		return resolvePulledTaskSub(p, parts[0], parts[1])
	}
	local := filepath.Join(p.Root, filepath.FromSlash(cleaned))
	if !isSubPath(p.Root, local) {
		return "", "", errors.New("path escapes workspace")
	}
	return local, cleaned, nil
}

func resolvePulledTaskSub(p workspace.Paths, taskID, sub string) (string, string, error) {
	switch sub {
	case "chat.md", ".run/chat.md":
		return filepath.Join(p.Task(taskID), ".run", "chat.md"), filepath.ToSlash(filepath.Join("tasks", taskID, "chat.md")), nil
	case "progress.log", ".run/progress.log":
		return filepath.Join(p.Task(taskID), ".run", "progress.log"), filepath.ToSlash(filepath.Join("tasks", taskID, "progress.log")), nil
	}
	if strings.HasPrefix(sub, "attachments/") || strings.HasPrefix(sub, "scratch/") {
		local := filepath.Join(p.Task(taskID), filepath.FromSlash(sub))
		if !isSubPath(p.Task(taskID), local) {
			return "", "", errors.New("path escapes task directory")
		}
		return local, filepath.ToSlash(filepath.Join("tasks", taskID, sub)), nil
	}
	return "", "", errors.New("unsupported task subpath")
}

func copyPulledFile(p workspace.Paths, localPath, remoteDir, remoteRel string, maxBytes int64, st *syncState, now int64) (string, int64, error) {
	info, err := os.Stat(localPath)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("only regular files can be pulled")
	}
	if info.Size() > maxBytes {
		return "", 0, fmt.Errorf("file exceeds on-demand pull limit (%d KB)", maxBytes/1024)
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", 0, err
	}
	outRel, outData := wrapNonMarkdownForMobile(remoteRel, data)
	dst := filepath.Join(remoteDir, filepath.FromSlash(outRel))
	if err := workspace.AtomicWrite(dst, outData, 0600); err != nil {
		return "", 0, err
	}
	localRel, _ := filepath.Rel(p.Root, localPath)
	st.Cache[outRel] = cacheRecord{LocalRel: filepath.ToSlash(localRel), Hash: hashBytes(outData), SyncedAt: now, Pulled: true}
	return outRel, info.Size(), nil
}

func wrapNonMarkdownForMobile(remoteRel string, data []byte) (string, []byte) {
	ext := strings.ToLower(filepath.Ext(remoteRel))
	lang, wrappable := wrappableTextExts[ext]
	if !wrappable || len(data) > maxWrapTextBytes {
		return remoteRel, data
	}
	body := fmt.Sprintf("# %s\n\n```%s\n%s\n```\n", remoteRel, lang, strings.TrimRight(string(data), "\n"))
	return remoteRel + ".md", []byte(body)
}

func renderPullResult(mode string, results []string) string {
	var b strings.Builder
	b.WriteString(defaultPullTemplate(mode))
	b.WriteString("\n## Pulled\n\n")
	for _, line := range results {
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}
