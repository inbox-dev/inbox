package runner

import (
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var namingLink = regexp.MustCompile(`\]\(<?((?:(?:vscode://file|file://)/|attachments/|scratch/)[^\s<>)]*)>?\)`)
var namingAttachment = regexp.MustCompile(`^(?:pasted-text-[A-Za-z0-9-]+|[a-fA-F0-9-]{36}-pasted-text)\.txt$`)

// Expand only prose attached to this request. Classification must never read
// arbitrary linked project files or follow attachments outside their owner.
func namingText(source, raw string) string {
	owner := filepath.Dir(source)
	dirs := []string{filepath.Join(owner, "scratch"), filepath.Join(owner, "attachments")}
	if filepath.Base(source) == "new.md" || filepath.Base(source) == "compose.md" {
		dirs = append(dirs, filepath.Join(owner, "attach"))
	}
	allowed := map[string]bool{}
	ownerReal, _ := filepath.EvalSymlinks(owner)
	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if real, err := filepath.EvalSymlinks(dir); err == nil && filepath.Dir(real) == ownerReal {
			allowed[real] = true
		}
	}
	seen := map[string]bool{}
	remaining := 4000
	return namingLink.ReplaceAllStringFunc(raw, func(link string) string {
		match := namingLink.FindStringSubmatch(link)
		u, err := url.Parse(match[1])
		if err != nil {
			return link
		}
		path := u.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(owner, path)
		}
		if !namingAttachment.MatchString(filepath.Base(path)) {
			return link
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil || !allowed[filepath.Dir(real)] {
			return link
		}
		if seen[real] || remaining <= 0 {
			return "]()"
		}
		f, err := os.Open(real)
		if err != nil {
			return link
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return link
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(remaining)))
		if err != nil {
			return link
		}
		seen[real] = true
		remaining -= len(data)
		slog.Info("naming attachment expanded", "task", filepath.Base(owner), "chars", len(data))
		return "]()\n" + strings.ToValidUTF8(string(data), "") + "\n"
	})
}

func isAnonymousQueueTitle(title string) bool {
	suffix, ok := strings.CutPrefix(title, "request-")
	if !ok || len(suffix) != 12 {
		return false
	}
	for _, r := range suffix {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
