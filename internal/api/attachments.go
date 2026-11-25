package api

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func (s *Service) CreateAttachment(taskID string, req AttachmentInput) (AttachmentResponse, error) {
	if err := s.paths.Ensure(); err != nil {
		return AttachmentResponse{}, err
	}
	var dir, sourceDir string
	if taskID == "" || taskID == "new" {
		dir = filepath.Join(s.paths.Root, "inbox", ".attachments")
		sourceDir = s.paths.Root
	} else {
		t, err := s.loadTask(taskID)
		if err != nil {
			return AttachmentResponse{}, err
		}
		dir = filepath.Join(t.Path, "attachments")
		sourceDir = t.Path
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return AttachmentResponse{}, err
	}
	return writeAttachmentToDir(dir, sourceDir, req)
}

func writeAttachmentToDir(dir, sourceDir string, req AttachmentInput) (AttachmentResponse, error) {
	var data []byte
	var err error
	name := strings.TrimSpace(req.Name)
	if req.SourcePath != "" {
		if !filepath.IsAbs(req.SourcePath) {
			return AttachmentResponse{}, fmt.Errorf("%w: source_path must be absolute", ErrInvalidInput)
		}
		info, statErr := os.Stat(req.SourcePath)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return AttachmentResponse{}, fmt.Errorf("%w: %s", ErrNotFound, req.SourcePath)
			}
			return AttachmentResponse{}, statErr
		}
		if !info.Mode().IsRegular() {
			return AttachmentResponse{}, fmt.Errorf("%w: attachment source is not a regular file", ErrInvalidInput)
		}
		if info.Size() > maxAttachmentBytes {
			return AttachmentResponse{}, fmt.Errorf("%w: attachment exceeds 100 MiB", ErrTooLarge)
		}
		data, err = os.ReadFile(req.SourcePath)
		if err != nil {
			return AttachmentResponse{}, err
		}
		if name == "" {
			name = filepath.Base(req.SourcePath)
		}
	} else {
		data, err = base64.StdEncoding.DecodeString(req.ContentBase64)
		if err != nil {
			return AttachmentResponse{}, fmt.Errorf("%w: invalid base64 content", ErrInvalidInput)
		}
		if len(data) > maxAttachmentBytes {
			return AttachmentResponse{}, fmt.Errorf("%w: attachment exceeds 100 MiB", ErrTooLarge)
		}
	}
	cleanName := sanitizeDisplayFilename(name)
	storedName := sanitizeStoredFilename(cleanName)
	file := filepath.Join(dir, randomHex(8)+"-"+storedName)
	if err := workspace.AtomicWrite(file, data, 0600); err != nil {
		return AttachmentResponse{}, err
	}
	rel, err := filepath.Rel(sourceDir, file)
	if err != nil {
		return AttachmentResponse{}, err
	}
	relSlash := filepath.ToSlash(rel)
	encoded := (&url.URL{Path: relSlash}).String()
	encoded = strings.NewReplacer("(", "%28", ")", "%29").Replace(encoded)
	label := strings.NewReplacer("[", `\[`, "]", `\]`, `\`, `\\`).Replace(cleanName)
	prefix := ""
	if isImageFilename(cleanName) {
		prefix = "!"
	}
	return AttachmentResponse{
		Path:         file,
		RelativePath: relSlash,
		Markdown:     fmt.Sprintf("%s[%s](%s)", prefix, label, encoded),
	}, nil
}

func sanitizeDisplayFilename(raw string) string {
	base := filepath.Base(strings.ReplaceAll(raw, `\`, "/"))
	var b strings.Builder
	for _, r := range base {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteByte('-')
		} else {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 160 {
		out = out[len(out)-160:]
	}
	if out == "" || out == "." || out == ".." {
		return "attachment.bin"
	}
	return out
}

func sanitizeStoredFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || out == "." || out == ".." {
		return "attachment.bin"
	}
	return out
}

func isImageFilename(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return true
	}
	return false
}
