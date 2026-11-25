package runner

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/inbox-dev/inbox/internal/workspace"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Copy only files linked beside the saved Markdown document. Do not follow
// arbitrary absolute links or references escaping its directory.
var attachmentRE = regexp.MustCompile(`(!?\[[^\]\n]*\]\()([^\)\n]+)(\))`)

// The model writes a temporary handoff document. Keep links in its published
// receipt pointing at the canonical document after that handoff is removed.
func rewriteReceiptSelfLinks(markdown, task string) string {
	draft := filepath.Clean(filepath.Join(task, ".run", "next-receipt.md"))
	return attachmentRE.ReplaceAllStringFunc(markdown, func(mark string) string {
		parts := attachmentRE.FindStringSubmatch(mark)
		target := parts[2]
		wrapped := strings.HasPrefix(target, "<") && strings.HasSuffix(target, ">")
		if wrapped {
			target = target[1 : len(target)-1]
		}
		var replacement string
		if target == ".run/next-receipt.md" || target == "./.run/next-receipt.md" {
			replacement = "receipt.md"
		} else if parsed, err := url.Parse(target); err == nil {
			decoded, err := url.PathUnescape(parsed.Path)
			if filepath.VolumeName(draft) != "" {
				decoded = strings.TrimPrefix(decoded, "/")
			}
			if err == nil && filepath.Clean(filepath.FromSlash(decoded)) == draft {
				parsed.Path = filepath.ToSlash(filepath.Join(task, "receipt.md"))
				if filepath.VolumeName(draft) != "" {
					parsed.Path = "/" + parsed.Path
				}
				parsed.RawPath = ""
				replacement = parsed.String()
			}
		}
		if replacement == "" {
			return mark
		}
		if wrapped {
			replacement = "<" + replacement + ">"
		}
		return parts[1] + replacement + parts[3]
	})
}

func copyAttachments(source, task, text string) (string, error) {
	updated, _, err := copyAttachmentsWithCleanup("", source, task, text)
	return updated, err
}

func isCleanupEligibleAttachment(root, source, original string) bool {
	if root == "" {
		return false
	}
	cleanRoot := filepath.Clean(root)
	cleanOrig := filepath.Clean(original)
	rel, err := filepath.Rel(cleanRoot, cleanOrig)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	dir := filepath.Dir(cleanOrig)
	if dir == cleanRoot || dir == filepath.Join(cleanRoot, "inbox") {
		base := filepath.Base(cleanOrig)
		return base != "new.md" && base != "compose.md" && !strings.HasPrefix(base, ".")
	}
	if dir == filepath.Join(cleanRoot, "inbox", ".attachments") || dir == filepath.Join(cleanRoot, "attach") {
		return !strings.HasPrefix(filepath.Base(cleanOrig), ".")
	}
	for _, statusDir := range workspace.AllViewDirs() {
		if dir == filepath.Join(cleanRoot, statusDir) {
			return true
		}
	}
	// Files pasted directly inside tasks/<id>/ beside receipt.md (excluding
	// canonical task files and attachments/scratch subdirectories).
	if filepath.Dir(dir) == filepath.Join(cleanRoot, "tasks") {
		base := filepath.Base(cleanOrig)
		return !isOne(base, "receipt.md", "result.md", "request.md", "ask.md", "replies.md", "reply.md") && !strings.HasPrefix(base, ".")
	}
	return false
}

func cleanupAttachments(paths []string) {
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("pasted attachment cleanup failed", "path", p, "error", err)
		}
	}
}

func copyAttachmentsWithCleanup(root, source, task, text string) (string, []string, error) {
	var copyErr error
	var cleanup []string
	result := attachmentRE.ReplaceAllStringFunc(text, func(mark string) string {
		parts := attachmentRE.FindStringSubmatch(mark)
		raw := strings.Trim(parts[2], "<>")
		if decoded, err := url.PathUnescape(raw); err == nil {
			raw = decoded
		}
		if strings.Contains(raw, "://") || filepath.IsAbs(raw) || strings.HasPrefix(raw, "#") {
			return mark
		}
		var original string
		var info os.FileInfo
		var err error
		if root != "" {
			cleanRoot := filepath.Clean(root)
			cleanTask := filepath.Clean(task)
			taskAttachDir := filepath.Join(cleanTask, "attachments")
			for _, viewDir := range workspace.AllViewDirs() {
				candidate := filepath.Clean(filepath.Join(cleanRoot, viewDir, raw))
				if filepath.Dir(candidate) == taskAttachDir {
					if st, stErr := os.Lstat(candidate); stErr == nil && st.Mode().IsRegular() {
						return parts[1] + filepath.ToSlash(filepath.Join("attachments", filepath.Base(candidate))) + parts[3]
					}
				}
			}
			attachDir := filepath.Join(cleanRoot, "attach")
			if candidate := filepath.Clean(filepath.Join(filepath.Dir(source), raw)); filepath.Dir(candidate) == attachDir {
				if st, stErr := os.Lstat(candidate); stErr == nil {
					original, info, err = candidate, st, nil
				}
			}
			if original == "" {
				for _, viewDir := range workspace.AllViewDirs() {
					candidate := filepath.Clean(filepath.Join(cleanRoot, viewDir, raw))
					if filepath.Dir(candidate) == attachDir {
						if st, stErr := os.Lstat(candidate); stErr == nil {
							original, info, err = candidate, st, nil
							break
						}
					}
				}
			}
		}
		if original == "" {
			rel, relErr := filepath.Rel(filepath.Dir(source), filepath.Join(filepath.Dir(source), raw))
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return mark
			}
			original = filepath.Join(filepath.Dir(source), raw)
			info, err = os.Lstat(original)
			if errors.Is(err, os.ErrNotExist) && root != "" && filepath.Base(raw) == raw {
				// Also locate images dropped next to a status symlink (e.g. needs-you/image.png).
				for _, statusDir := range workspace.AllViewDirs() {
					candidate := filepath.Join(root, statusDir, raw)
					if st, stErr := os.Lstat(candidate); stErr == nil && st.Mode().IsRegular() {
						original, info, err = candidate, st, nil
						break
					}
				}
			}
		}
		if errors.Is(err, os.ErrNotExist) {
			return mark
		}
		if err != nil {
			copyErr = err
			return mark
		}
		if !info.Mode().IsRegular() {
			copyErr = fmt.Errorf("attachment %q is not a regular file", raw)
			return mark
		}
		if info.Size() > 100*1024*1024 {
			copyErr = fmt.Errorf("attachment %q exceeds 100 MB", raw)
			return mark
		}
		destDir := filepath.Join(task, "attachments")
		if err := os.MkdirAll(destDir, 0700); err != nil {
			copyErr = err
			return mark
		}
		baseName := filepath.Base(raw)
		dest := filepath.Join(destDir, baseName)
		if _, err := os.Stat(dest); err == nil {
			srcHash, _ := fileHash(original)
			dstHash, _ := fileHash(dest)
			if srcHash == dstHash {
				if isCleanupEligibleAttachment(root, source, original) {
					cleanup = append(cleanup, original)
				}
				return parts[1] + filepath.ToSlash(filepath.Join("attachments", baseName)) + parts[3]
			}
			ext := filepath.Ext(baseName)
			stem := strings.TrimSuffix(baseName, ext)
			for suffix := 2; ; suffix++ {
				candidate := fmt.Sprintf("%s-%d%s", stem, suffix, ext)
				dest = filepath.Join(destDir, candidate)
				if _, statErr := os.Lstat(dest); errors.Is(statErr, os.ErrNotExist) {
					baseName = candidate
					break
				}
			}
		}
		in, err := os.Open(original)
		if err != nil {
			copyErr = err
			return mark
		}
		defer in.Close()
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			copyErr = err
			return mark
		}
		_, copyErr = io.Copy(out, in)
		if closeErr := out.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			_ = os.Remove(dest)
			return mark
		}
		if isCleanupEligibleAttachment(root, source, original) {
			cleanup = append(cleanup, original)
		}
		return parts[1] + filepath.ToSlash(filepath.Join("attachments", baseName)) + parts[3]
	})
	return result, cleanup, copyErr
}
func fileHash(path string) ([32]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return [32]byte{}, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return [32]byte{}, err
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}
