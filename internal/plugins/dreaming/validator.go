package dreaming

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/inbox-dev/inbox/internal/workspace"
)

type PageStat struct {
	File  string `json:"file"`
	Kind  string `json:"kind"`
	Chars int    `json:"chars"`
	Limit *int   `json:"limit"`
}

type ValidationReport struct {
	OK         bool       `json:"ok"`
	GitRoot    string     `json:"git_root"`
	DirtyCount int        `json:"dirty_count"`
	DirtyFiles []string   `json:"dirty_files"`
	Errors     []string   `json:"errors"`
	Warnings   []string   `json:"warnings"`
	Stats      []PageStat `json:"stats"`
}

func gitRun(repo string, args ...string) (string, string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func verifyKnowledgeGitRoot(knowDir string) (bool, string) {
	stdout, stderr, err := gitRun(knowDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return false, "not a git repository: " + strings.TrimSpace(stderr)
	}
	top, err := filepath.EvalSymlinks(strings.TrimSpace(stdout))
	if err != nil {
		top = filepath.Clean(strings.TrimSpace(stdout))
	}
	expected, err := filepath.EvalSymlinks(knowDir)
	if err != nil {
		expected = filepath.Clean(knowDir)
	}
	if top != expected {
		return false, fmt.Sprintf("git root mismatch: expected %s, got %s", expected, top)
	}
	return true, top
}

func dirtyGitFiles(knowDir string) []string {
	stdout, stderr, err := gitRun(knowDir, "status", "--porcelain")
	if err != nil {
		return []string{"git-status-error:" + strings.TrimSpace(stderr)}
	}
	var out []string
	for _, line := range strings.Split(stdout, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Validate checks library/knowledge/ budgets, local links, and optional git cleanliness.
func Validate(p workspace.Paths, opts Options, requireClean, checkLinks bool) ValidationReport {
	knowDir := filepath.Join(p.Root, opts.KnowledgeRel)
	report := ValidationReport{
		DirtyFiles: []string{},
		Errors:     []string{},
		Warnings:   []string{},
		Stats:      []PageStat{},
	}
	info, err := os.Stat(knowDir)
	if err != nil || !info.IsDir() {
		report.Errors = append(report.Errors, fmt.Sprintf("knowledge dir missing: %s", knowDir))
		return report
	}

	gitOK, gitMsg := verifyKnowledgeGitRoot(knowDir)
	report.GitRoot = gitMsg
	if gitOK {
		report.DirtyFiles = dirtyGitFiles(knowDir)
		report.DirtyCount = len(report.DirtyFiles)
		if requireClean && report.DirtyCount > 0 {
			sample := report.DirtyFiles
			if len(sample) > 5 {
				sample = sample[:5]
			}
			report.Errors = append(report.Errors, fmt.Sprintf("knowledge git repo has uncommitted changes (%d entries): %s", report.DirtyCount, strings.Join(sample, ", ")))
		}
	} else if requireClean {
		report.Warnings = append(report.Warnings, gitMsg)
	}

	projectHubMode := filepath.Clean(opts.KnowledgeRel) == "projects"
	var mdFiles []string
	_ = filepath.WalkDir(knowDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if projectHubMode && path != knowDir {
			rel, relErr := filepath.Rel(knowDir, path)
			if relErr == nil {
				parts := strings.Split(filepath.ToSlash(rel), "/")
				if d.IsDir() && len(parts) == 2 && parts[1] != "knowledge" {
					return filepath.SkipDir
				}
				if !d.IsDir() && (len(parts) < 3 || parts[1] != "knowledge") {
					return nil
				}
			}
		}
		if !d.IsDir() && strings.EqualFold(filepath.Ext(d.Name()), ".md") {
			mdFiles = append(mdFiles, path)
		}
		return nil
	})
	sort.Strings(mdFiles)

	for _, md := range mdFiles {
		rel, err := filepath.Rel(knowDir, md)
		if err != nil {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		parts := strings.Split(relSlash, "/")
		// Normalize projects/<project>/knowledge/<file> to [<project>, <file>] for budget rules.
		budgetParts := parts
		if projectHubMode && len(parts) >= 3 && parts[1] == "knowledge" {
			budgetParts = append([]string{parts[0]}, parts[2:]...)
		}
		base := budgetParts[len(budgetParts)-1]
		text := readTextSafe(md)
		chars := utf8.RuneCountInString(text)

		kind := "other"
		var limit *int
		switch {
		case base == "README.md" && len(budgetParts) == 1:
			kind = "index"
			v := opts.Budgets.IndexMaxChars
			limit = &v
		case len(budgetParts) == 2 && base == "README.md":
			kind = "readme"
			v := opts.Budgets.ReadmeMaxChars
			limit = &v
		case len(budgetParts) == 2 && base == "changelog.md":
			kind = "changelog"
		case len(budgetParts) == 2 && strings.HasSuffix(strings.ToLower(base), ".md"):
			kind = "topic"
			v := opts.Budgets.TopicMaxChars
			limit = &v
		case len(budgetParts) == 1:
			kind = "single"
			if chars > opts.Budgets.SingleFileSplitThreshold {
				report.Warnings = append(report.Warnings, fmt.Sprintf("single-file topic %s has %d chars (> %d); consider splitting into directory", relSlash, chars, opts.Budgets.SingleFileSplitThreshold))
			}
		}

		report.Stats = append(report.Stats, PageStat{
			File:  relSlash,
			Kind:  kind,
			Chars: chars,
			Limit: limit,
		})
		if limit != nil && chars > *limit {
			report.Errors = append(report.Errors, fmt.Sprintf("budget exceeded: %s has %d chars (limit %d) — run compact-topic", relSlash, chars, *limit))
		}

		if checkLinks {
			for _, linked := range extractLocalPaths(text, filepath.Dir(md)) {
				if _, statErr := os.Stat(linked); statErr != nil {
					msg := fmt.Sprintf("broken link in %s: %s", relSlash, linked)
					if kind == "index" || kind == "readme" || kind == "topic" {
						report.Errors = append(report.Errors, msg)
					} else {
						report.Warnings = append(report.Warnings, msg)
					}
				}
			}
		}
	}

	report.OK = len(report.Errors) == 0
	return report
}
