package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/importer"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func inferSubmitProject(p workspace.Paths, project, parent string) string {
	if strings.TrimSpace(project) != "" || strings.TrimSpace(parent) != "" {
		return project
	}
	cfg, err := settings.Load(p)
	if err != nil || len(cfg.Projects) == 0 {
		return ""
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return settings.MatchProjectByPath(cfg.Projects, cwd)
}

func projectsCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "add":
			return projectsAddCommand(p, args[1:], out)
		case "rm", "remove":
			return projectsRemoveCommand(p, args[1:], out)
		case "import":
			return projectsImportCommand(p, args[1:], in, out)
		case "list":
			return projectsListCommand(p, args[1:], out)
		}
	}
	return projectsListCommand(p, args, out)
}

func projectsListCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("projects", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, i18n.T(lang, "cli.task.flag.json"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("projects [list|add|import|rm] [--json]")
	}
	projects, err := workspace.ListProjects(p)
	if err != nil {
		return err
	}
	if *jsonOutput {
		return printJSON(out, projects)
	}
	cfg, _ := settings.Load(p)
	if len(cfg.Projects) == 0 && len(projects) == 0 {
		fmt.Fprintln(out, i18n.T(lang, "cli.task.projects.empty"))
		return nil
	}
	stats := map[string]workspace.ProjectSummary{}
	for _, proj := range projects {
		stats[proj.Name] = proj
	}
	if len(cfg.Projects) > 0 {
		names := make([]string, 0, len(cfg.Projects))
		for name := range cfg.Projects {
			names = append(names, name)
		}
		sort.Strings(names)
		fmt.Fprintf(out, "%-18s %6s %8s  %-9s  %s\n", "PROJECT", "ACTIVE", "ARCHIVED", "AGENTS.md", "PATH")
		for _, name := range names {
			dir := cfg.Projects[name]
			s := stats[name]
			agentsMark := "-"
			if hasProjectAgentsFile(dir) {
				agentsMark = "yes"
			}
			fmt.Fprintf(out, "%-18s %6d %8d  %-9s  %s\n", name, s.ActiveCount, s.ArchivedCount, agentsMark, dir)
		}
		return nil
	}
	fmt.Fprintf(out, "%-18s %6s %8s %9s %9s  %s\n", "PROJECT", "ACTIVE", "ARCHIVED", "ARTIFACTS", "KNOWLEDGE", "INDEX")
	for _, proj := range projects {
		fmt.Fprintf(out, "%-18s %6d %8d %9d %9d  %s\n",
			proj.Name, proj.ActiveCount, proj.ArchivedCount, proj.ArtifactCount, proj.KnowledgeCount,
			workspace.FileLink(proj.IndexPath))
	}
	return nil
}

func hasProjectAgentsFile(dir string) bool {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func projectsAddCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("projects add", flag.ContinueOnError)
	nameFlag := fs.String("name", "", "project name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("projects add [PATH] [--name NAME]")
	}
	target := ""
	if fs.NArg() == 1 {
		target = fs.Arg(0)
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		target = cwd
	}
	absPath, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	if cfg.Projects == nil {
		cfg.Projects = map[string]string{}
	}
	name := strings.TrimSpace(*nameFlag)
	if name == "" {
		used := map[string]bool{}
		for existing := range cfg.Projects {
			used[strings.ToLower(existing)] = true
		}
		name = importer.SuggestProjectName(absPath, used)
	}
	cfg.Projects[name] = absPath
	if err := settings.Save(p, cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "added project %s -> %s\n", name, absPath)
	return nil
}

func projectsRemoveCommand(p workspace.Paths, args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("projects rm NAME")
	}
	name := strings.TrimSpace(args[0])
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	if _, ok := cfg.Projects[name]; !ok {
		return fmt.Errorf("project %q is not configured", name)
	}
	delete(cfg.Projects, name)
	if err := settings.Save(p, cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "removed project %s\n", name)
	return nil
}

func projectsImportCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("projects import", flag.ContinueOnError)
	from := fs.String("from", "auto", "source: auto, codex, vscode, cursor")
	yes := fs.Bool("yes", false, "import all discovered projects without prompting")
	dryRun := fs.Bool("dry-run", false, "preview discovered projects without saving")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("projects import [--from auto|codex|vscode|cursor] [--yes] [--dry-run] [DIR]")
	}
	scanDir := ""
	if fs.NArg() == 1 {
		scanDir = fs.Arg(0)
	}
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	candidates := importer.DiscoverProjects(importer.DiscoverOptions{
		WorkspaceRoot: p.Root,
		Source:        *from,
		ScanDir:       scanDir,
		Existing:      cfg.Projects,
	})
	if len(candidates) == 0 {
		fmt.Fprintln(out, "No new projects found to import.")
		return nil
	}
	fmt.Fprintf(out, "%-3s %-18s %-8s %-9s %s\n", "#", "NAME", "SOURCE", "AGENTS.md", "PATH")
	for i, c := range candidates {
		agentsMark := "-"
		if c.HasAgentsMD {
			agentsMark = "yes"
		}
		fmt.Fprintf(out, "%-3d %-18s %-8s %-9s %s\n", i+1, c.Name, c.Source, agentsMark, c.Path)
	}
	if *dryRun {
		return nil
	}
	selected := candidates
	if !*yes {
		scanner := bufio.NewScanner(in)
		choice, err := ask(scanner, out, "Import projects (all / comma-separated numbers / none)", "all")
		if err != nil {
			return err
		}
		selected, err = parseImportSelection(choice, candidates)
		if err != nil {
			return err
		}
	}
	if len(selected) == 0 {
		fmt.Fprintln(out, "No projects imported.")
		return nil
	}
	if cfg.Projects == nil {
		cfg.Projects = map[string]string{}
	}
	for _, c := range selected {
		cfg.Projects[c.Name] = c.Path
	}
	if err := settings.Save(p, cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "Imported %d project(s).\n", len(selected))
	return nil
}

func parseImportSelection(raw string, candidates []importer.ProjectCandidate) ([]importer.ProjectCandidate, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || trimmed == "all" || trimmed == "a" || trimmed == "y" || trimmed == "yes" {
		return candidates, nil
	}
	if trimmed == "none" || trimmed == "n" || trimmed == "no" || trimmed == "0" {
		return nil, nil
	}
	var out []importer.ProjectCandidate
	seen := map[int]bool{}
	for _, part := range strings.Split(trimmed, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx, err := strconv.Atoi(part)
		if err != nil || idx < 1 || idx > len(candidates) {
			return nil, fmt.Errorf("invalid selection %q (expected 1..%d, all, or none)", part, len(candidates))
		}
		if !seen[idx] {
			seen[idx] = true
			out = append(out, candidates[idx-1])
		}
	}
	return out, nil
}
