package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	maxProjectSummaryRunes = 200
	maxProjectReadBytes    = 4096
)

func buildClassificationPrompt(paths workspace.Paths, cfg settings.Config, projects []string, needSlug, needProject bool, taskText string) string {
	excerpt := taskText[:min(len(taskText), 4000)]
	if !needProject || len(projects) == 0 {
		return fmt.Sprintf("Name and route this task. Return only one JSON object with keys slug and project. slug must be 2 to 4 lowercase English words separated by hyphens. project must be one of %q, or \"\" (empty string) when the task is a general question or does not belong to any listed project. Do not call tools or read files. Need slug: %t. Need project: %t. Task:\n<<<\n%s\n>>>", projects, needSlug, needProject, excerpt)
	}
	catalog := buildProjectCatalog(paths, cfg, projects)
	return fmt.Sprintf("Name and route this task. Return only one JSON object with keys slug and project. slug must be 2 to 4 lowercase English words separated by hyphens. project must be one of %q, or \"\" (empty string) when the task is a general question or does not belong to any listed project. Match the task to the single best project using both project names and descriptions below. Do not call tools or read files. Need slug: %t. Need project: %t.\nRegistered projects:\n%s\nTask:\n<<<\n%s\n>>>", projects, needSlug, needProject, catalog, excerpt)
}

func buildProjectCatalog(paths workspace.Paths, cfg settings.Config, projects []string) string {
	lines := make([]string, 0, len(projects))
	for _, name := range projects {
		summary := summarizeProjectForRouting(paths, cfg, name)
		if summary != "" {
			lines = append(lines, fmt.Sprintf("- %s: %s", name, summary))
		} else {
			lines = append(lines, "- "+name)
		}
	}
	return strings.Join(lines, "\n")
}

func summarizeProjectForRouting(paths workspace.Paths, cfg settings.Config, name string) string {
	var parts []string
	seen := map[string]bool{}
	add := func(raw string) {
		text := compactOneLine(raw)
		if text == "" {
			return
		}
		key := strings.ToLower(text)
		if seen[key] {
			return
		}
		seen[key] = true
		parts = append(parts, text)
	}
	if hint := strings.TrimSpace(cfg.ProjectHints[name]); hint != "" {
		add(hint)
	}
	knowledgeHeadings := readProjectKnowledgeHeadings(filepath.Join(paths.Root, "projects", name, "knowledge"))
	for _, heading := range knowledgeHeadings {
		add(heading)
	}
	if len(knowledgeHeadings) == 0 {
		if dir := strings.TrimSpace(cfg.Projects[name]); dir != "" {
			add(readRepoSummary(dir, name))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return truncateRunes(strings.Join(parts, " · "), maxProjectSummaryRunes)
}

func readProjectKnowledgeHeadings(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	hasReadme := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		lower := strings.ToLower(entry.Name())
		if lower == "changelog.md" {
			continue
		}
		if lower == "readme.md" {
			hasReadme = true
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if hasReadme {
		names = append([]string{"README.md"}, names...)
	}
	var headings []string
	for _, file := range names {
		if len(headings) >= 5 {
			break
		}
		if h := readFirstMarkdownHeading(filepath.Join(dir, file)); h != "" {
			headings = append(headings, h)
		}
	}
	return headings
}

func readRepoSummary(dir, projectName string) string {
	for _, candidate := range []string{"AGENTS.md", "README.md", "readme.md"} {
		path := filepath.Join(dir, candidate)
		head, blurb := readMarkdownHeadingAndBlurb(path)
		if head == "" && blurb == "" {
			continue
		}
		if head != "" && !strings.EqualFold(head, projectName) && blurb != "" {
			return head + " — " + blurb
		}
		if blurb != "" {
			return blurb
		}
		return head
	}
	return ""
}

func readFirstMarkdownHeading(path string) string {
	head, _ := readMarkdownHeadingAndBlurb(path)
	return head
}

func readMarkdownHeadingAndBlurb(path string) (string, string) {
	raw, err := readHeadBytes(path, maxProjectReadBytes)
	if err != nil {
		return "", ""
	}
	_, body := workspace.ReadDocument(string(raw))
	var heading, blurb string
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "<!--") || strings.HasPrefix(trimmed, "---") || strings.HasPrefix(trimmed, "![") {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if heading == "" {
				heading = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			}
			continue
		}
		if strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "|") || strings.HasPrefix(trimmed, "```") {
			continue
		}
		blurb = trimmed
		break
	}
	return heading, blurb
}

func readHeadBytes(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, limit)
	n, err := f.Read(buf)
	if n == 0 && err != nil {
		return nil, err
	}
	return buf[:n], nil
}
