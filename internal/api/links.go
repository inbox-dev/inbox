package api

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

var (
	anchorLineRE = regexp.MustCompile(`^L([1-9]\d*)(?:-L([1-9]\d*))?$`)
	suffixLineRE = regexp.MustCompile(`:([1-9]\d*)(?::([1-9]\d*))?$`)
	schemeRE     = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
)

func (s *Service) ResolveLink(req ResolveLinkRequest) (ResolveLinkResponse, error) {
	href := strings.TrimSpace(req.Href)
	if href == "" {
		return ResolveLinkResponse{}, fmt.Errorf("%w: empty link", ErrInvalidInput)
	}
	if strings.HasPrefix(strings.ToLower(href), "http://") || strings.HasPrefix(strings.ToLower(href), "https://") {
		if _, err := url.ParseRequestURI(href); err != nil {
			return ResolveLinkResponse{}, fmt.Errorf("%w: invalid web URL", ErrInvalidInput)
		}
		return ResolveLinkResponse{Kind: "web", Target: href, Source: req.Source}, nil
	}
	dest, frag, _ := strings.Cut(href, "#")
	var line, col, endLine int
	if m := anchorLineRE.FindStringSubmatch(frag); m != nil {
		line, _ = strconv.Atoi(m[1])
		if m[2] != "" {
			endLine, _ = strconv.Atoi(m[2])
			if endLine < line {
				return ResolveLinkResponse{}, fmt.Errorf("%w: invalid line range", ErrInvalidInput)
			}
		}
	}
	if m := suffixLineRE.FindStringSubmatchIndex(dest); m != nil {
		sub := suffixLineRE.FindStringSubmatch(dest)
		dest = dest[:m[0]]
		if line == 0 {
			line, _ = strconv.Atoi(sub[1])
		}
		if sub[2] != "" {
			col, _ = strconv.Atoi(sub[2])
		}
	}
	source := strings.TrimSpace(req.Source)
	if strings.HasPrefix(strings.ToLower(source), "file:") {
		p, err := fileURIToPath(source)
		if err != nil {
			return ResolveLinkResponse{}, err
		}
		source = p
	}
	var target string
	if strings.HasPrefix(strings.ToLower(dest), "file:") {
		p, err := fileURIToPath(dest)
		if err != nil {
			return ResolveLinkResponse{}, err
		}
		target = p
	} else {
		if !filepath.IsAbs(dest) && schemeRE.MatchString(dest) {
			return ResolveLinkResponse{}, fmt.Errorf("%w: unsupported link scheme", ErrInvalidInput)
		}
		if strings.HasPrefix(dest, "//") {
			return ResolveLinkResponse{}, fmt.Errorf("%w: unsupported network path", ErrInvalidInput)
		}
		decoded, err := url.PathUnescape(dest)
		if err != nil || strings.ContainsRune(decoded, '\x00') {
			return ResolveLinkResponse{}, fmt.Errorf("%w: invalid link encoding", ErrInvalidInput)
		}
		decoded = strings.NewReplacer(`\(`, "(", `\)`, ")", `\ `, " ").Replace(decoded)
		if filepath.IsAbs(decoded) {
			target = filepath.Clean(decoded)
		} else {
			if source == "" || !filepath.IsAbs(source) {
				return ResolveLinkResponse{}, fmt.Errorf("%w: relative link requires absolute source", ErrInvalidInput)
			}
			if decoded == "" {
				target = source
			} else {
				target = filepath.Clean(filepath.Join(filepath.Dir(source), filepath.FromSlash(decoded)))
			}
		}
	}
	physical, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ResolveLinkResponse{}, fmt.Errorf("%w: %s", ErrNotFound, target)
		}
		return ResolveLinkResponse{}, err
	}
	if taskID := s.taskIDForReceipt(physical); taskID != "" {
		return ResolveLinkResponse{
			Kind: "task", Target: physical, Source: source,
			TaskID: taskID, Line: line, Column: col, EndLine: endLine,
		}, nil
	}
	return ResolveLinkResponse{
		Kind: "file", Target: physical, Source: source,
		Line: line, Column: col, EndLine: endLine,
	}, nil
}

func (s *Service) taskIDForReceipt(physical string) string {
	rootReal, err := filepath.EvalSymlinks(s.paths.Root)
	if err != nil {
		rootReal = s.paths.Root
	}
	rel, err := filepath.Rel(workspace.New(rootReal).TasksDir(), physical)
	if err != nil {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) == 2 && workspace.SafeID(parts[0]) && parts[1] == "receipt.md" {
		return parts[0]
	}
	return ""
}

func fileURIToPath(raw string) (string, error) {
	return fileURIToPathForOS(raw, runtime.GOOS)
}

func fileURIToPathForOS(raw, goos string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || strings.ToLower(u.Scheme) != "file" || (u.Host != "" && u.Host != "localhost") {
		return "", fmt.Errorf("%w: invalid file URI", ErrInvalidInput)
	}
	p, err := url.PathUnescape(u.Path)
	if err != nil {
		return "", fmt.Errorf("%w: invalid file URI path", ErrInvalidInput)
	}
	// RFC 8089 encodes Windows drive paths as file:///C:/path; drop the leading slash.
	if goos == "windows" && len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
		p = p[1:]
	}
	if goos == "windows" {
		return strings.ReplaceAll(p, "/", `\`), nil
	}
	return filepath.Clean(filepath.FromSlash(p)), nil
}
