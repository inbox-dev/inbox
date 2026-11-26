package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// ProjectSummary describes one project hub in the Review / Governance View (projects/<name>/).
type ProjectSummary struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	IndexPath      string `json:"index_path"`
	ActiveCount    int    `json:"active_count"`
	ArchivedCount  int    `json:"archived_count"`
	ArtifactCount  int    `json:"artifact_count"`
	KnowledgeCount int    `json:"knowledge_count"`
	LastUpdated    string `json:"last_updated,omitempty"`
}

type projectTaskItem struct {
	task        Task
	project     string
	displayName string
	summary     string
	when        time.Time
	archiveRel  string // relative to projects/<project>/
	archiveAbs  string
}

// ListProjects returns every project hub discovered from tasks, projects/ directories,
// and settings/config.json.
func ListProjects(p Paths) ([]ProjectSummary, error) {
	tasks, err := List(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	names := discoverProjectNames(p, tasks)
	byProject := map[string]*ProjectSummary{}
	for _, name := range names {
		dir := p.Project(name)
		byProject[name] = &ProjectSummary{
			Name:           name,
			Path:           dir,
			IndexPath:      filepath.Join(dir, "INDEX.md"),
			ArtifactCount:  countRegularFiles(filepath.Join(dir, "artifacts")),
			KnowledgeCount: countRegularFiles(filepath.Join(dir, "knowledge")),
		}
	}
	for _, t := range tasks {
		proj := NormalizeProject(t.Meta.Project)
		entry, ok := byProject[proj]
		if !ok {
			dir := p.Project(proj)
			entry = &ProjectSummary{
				Name:           proj,
				Path:           dir,
				IndexPath:      filepath.Join(dir, "INDEX.md"),
				ArtifactCount:  countRegularFiles(filepath.Join(dir, "artifacts")),
				KnowledgeCount: countRegularFiles(filepath.Join(dir, "knowledge")),
			}
			byProject[proj] = entry
		}
		if t.Status == "closed" {
			entry.ArchivedCount++
		} else {
			entry.ActiveCount++
		}
		when := taskTimestamp(t).Format("2006-01-02")
		if when > entry.LastUpdated {
			entry.LastUpdated = when
		}
	}
	out := make([]ProjectSummary, 0, len(byProject))
	for _, item := range byProject {
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == DefaultProjectDir && out[j].Name != DefaultProjectDir {
			return false
		}
		if out[j].Name == DefaultProjectDir && out[i].Name != DefaultProjectDir {
			return true
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// SyncProjectViews projects closed tasks into projects/<project>/archive/YYYY-MM/
// symlinks and maintains per-project and top-level INDEX.md dashboards.
func SyncProjectViews(p Paths, style ...string) error {
	selected := ""
	if len(style) > 0 {
		selected = style[0]
	}
	tasks, err := List(p)
	if err != nil {
		return err
	}
	return syncProjectViews(p, selected, tasks)
}

func syncProjectViews(p Paths, style string, tasks []Task) error {
	if err := os.MkdirAll(p.ProjectsDir(), 0700); err != nil {
		return err
	}

	items := make([]projectTaskItem, 0, len(tasks))
	closedKeys := map[string]int{}
	for _, task := range tasks {
		proj := NormalizeProject(task.Meta.Project)
		when := taskTimestamp(task)
		if task.Status == "closed" {
			slug := archiveSlug(task)
			key := proj + "/" + when.Format("2006-01") + "/" + when.Format("02") + "-" + slug
			closedKeys[key]++
		}
		items = append(items, projectTaskItem{
			task:        task,
			project:     proj,
			displayName: taskDisplayTitle(task),
			summary:     taskSummaryLine(task),
			when:        when,
		})
	}

	wanted := map[string]string{}
	for i := range items {
		item := &items[i]
		if item.task.Status != "closed" {
			continue
		}
		month := item.when.Format("2006-01")
		day := item.when.Format("02")
		slug := archiveSlug(item.task)
		key := item.project + "/" + month + "/" + day + "-" + slug
		name := day + "-" + slug
		if closedKeys[key] > 1 && slug != item.task.ID {
			name += "-" + item.task.ID
		}
		name += ".md"
		archiveDir := filepath.Join(p.ProjectArchive(item.project), month)
		linkPath := filepath.Join(archiveDir, name)
		receipt := filepath.Join(item.task.Path, "receipt.md")
		item.archiveAbs = linkPath
		item.archiveRel = filepath.ToSlash(filepath.Join("archive", month, name))
		if runtime.GOOS != "windows" {
			rel, err := filepath.Rel(archiveDir, receipt)
			if err != nil {
				return err
			}
			wanted[linkPath] = rel
		}
	}

	var errs []error
	if runtime.GOOS != "windows" {
		if err := pruneArchiveLinks(p, wanted); err != nil {
			errs = append(errs, err)
		}
		linkPaths := make([]string, 0, len(wanted))
		for path := range wanted {
			linkPaths = append(linkPaths, path)
		}
		sort.Strings(linkPaths)
		for _, linkPath := range linkPaths {
			target := wanted[linkPath]
			if err := os.MkdirAll(filepath.Dir(linkPath), 0700); err != nil {
				errs = append(errs, err)
				continue
			}
			info, err := os.Lstat(linkPath)
			if err == nil {
				if info.Mode()&os.ModeSymlink != 0 {
					if old, readErr := os.Readlink(linkPath); readErr == nil && old == target {
						continue
					}
				}
				errs = append(errs, fmt.Errorf("archive path %s already exists; preserved", linkPath))
				continue
			}
			if !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
				continue
			}
			if err := os.Symlink(target, linkPath); err != nil {
				errs = append(errs, err)
			}
		}
	}

	projectNames := discoverProjectNames(p, tasks)
	byProject := map[string][]projectTaskItem{}
	var allArchived []projectTaskItem
	for _, item := range items {
		byProject[item.project] = append(byProject[item.project], item)
		if item.task.Status == "closed" {
			allArchived = append(allArchived, item)
		}
	}

	for _, name := range projectNames {
		projItems := byProject[name]
		if err := writeProjectIndex(p, style, name, projItems); err != nil {
			errs = append(errs, err)
		}
	}
	if err := writeRootProjectsIndex(p, projectNames, byProject, allArchived); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func pruneArchiveLinks(p Paths, wanted map[string]string) error {
	projectsDir := p.ProjectsDir()
	entries, err := os.ReadDir(projectsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	tasksDir := p.TasksDir()
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		archiveRoot := filepath.Join(projectsDir, entry.Name(), "archive")
		months, err := os.ReadDir(archiveRoot)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, month := range months {
			if !month.IsDir() {
				continue
			}
			monthDir := filepath.Join(archiveRoot, month.Name())
			files, err := os.ReadDir(monthDir)
			if err != nil {
				return err
			}
			for _, f := range files {
				if !strings.HasSuffix(f.Name(), ".md") {
					continue
				}
				full := filepath.Join(monthDir, f.Name())
				if _, ok := wanted[full]; ok {
					continue
				}
				info, err := os.Lstat(full)
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					continue
				}
				target, err := os.Readlink(full)
				if err != nil {
					return err
				}
				resolved := filepath.Clean(filepath.Join(monthDir, target))
				rel, err := filepath.Rel(tasksDir, resolved)
				parts := strings.Split(rel, string(filepath.Separator))
				if err == nil && len(parts) == 2 && SafeID(parts[0]) && parts[1] == "receipt.md" {
					if err := os.Remove(full); err != nil {
						return err
					}
				}
			}
			if remaining, err := os.ReadDir(monthDir); err == nil && len(remaining) == 0 {
				_ = os.Remove(monthDir)
			}
		}
		if remaining, err := os.ReadDir(archiveRoot); err == nil && len(remaining) == 0 {
			_ = os.Remove(archiveRoot)
		}
	}
	return nil
}

func findArchiveSymlink(p Paths, project, canonicalReceipt string) string {
	archiveRoot := p.ProjectArchive(project)
	months, err := os.ReadDir(archiveRoot)
	if err != nil {
		return ""
	}
	for _, month := range months {
		if !month.IsDir() {
			continue
		}
		monthDir := filepath.Join(archiveRoot, month.Name())
		files, err := os.ReadDir(monthDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if !strings.HasSuffix(f.Name(), ".md") {
				continue
			}
			candidate := filepath.Join(monthDir, f.Name())
			info, err := os.Lstat(candidate)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				continue
			}
			if resolved, err := filepath.EvalSymlinks(candidate); err == nil && resolved == canonicalReceipt {
				return candidate
			}
		}
	}
	return ""
}

func writeProjectIndex(p Paths, style, project string, items []projectTaskItem) error {
	dir := p.Project(project)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var active, archived []projectTaskItem
	for _, item := range items {
		if item.task.Status == "closed" {
			archived = append(archived, item)
		} else {
			active = append(active, item)
		}
	}
	sortItemsDesc(active)
	sortItemsDesc(archived)

	artifacts := listRelativeFiles(filepath.Join(dir, "artifacts"), dir, 20)
	knowledge := listRelativeFiles(filepath.Join(dir, "knowledge"), dir, 20)

	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", project)
	fmt.Fprintf(&b, "> Auto-generated project index · Active: %d · Archived: %d · Artifacts: %d · Knowledge: %d\n\n",
		len(active), len(archived), countRegularFiles(filepath.Join(dir, "artifacts")), countRegularFiles(filepath.Join(dir, "knowledge")))

	if len(active) > 0 {
		b.WriteString("## Active\n\n")
		b.WriteString("| Status | Task | Updated |\n|---|---|---|\n")
		for _, item := range active {
			target := ViewTarget(p, style, item.task.ID, item.task.Status, item.task.Meta)
			link := relativeMarkdownLink(dir, target, item.displayName)
			fmt.Fprintf(&b, "| `%s` | %s | %s |\n", item.task.Status, link, item.when.Format("2006-01-02"))
		}
		b.WriteString("\n")
	}

	if len(artifacts) > 0 || len(knowledge) > 0 {
		b.WriteString("## Assets\n\n")
		if len(artifacts) > 0 {
			b.WriteString("**Artifacts**\n")
			for _, rel := range artifacts {
				fmt.Fprintf(&b, "- [%s](%s)\n", escapeMDLabel(strings.TrimPrefix(rel, "artifacts/")), encodeMDTarget(rel))
			}
			b.WriteString("\n")
		}
		if len(knowledge) > 0 {
			b.WriteString("**Knowledge**\n")
			for _, rel := range knowledge {
				fmt.Fprintf(&b, "- [%s](%s)\n", escapeMDLabel(strings.TrimPrefix(rel, "knowledge/")), encodeMDTarget(rel))
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("## Archive\n\n")
	if len(archived) == 0 {
		b.WriteString("_No archived tasks yet._\n")
	} else {
		b.WriteString("| Date | Task | Summary |\n|---|---|---|\n")
		for _, item := range archived {
			var link string
			if runtime.GOOS != "windows" && item.archiveRel != "" {
				link = fmt.Sprintf("[%s](%s)", escapeMDLabel(item.displayName), encodeMDTarget(item.archiveRel))
			} else {
				link = relativeMarkdownLink(dir, filepath.Join(item.task.Path, "receipt.md"), item.displayName)
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", item.when.Format("2006-01-02"), link, escapeMDCell(item.summary))
		}
	}

	return writeIfChanged(filepath.Join(dir, "INDEX.md"), []byte(b.String()))
}

func writeRootProjectsIndex(p Paths, projects []string, byProject map[string][]projectTaskItem, allArchived []projectTaskItem) error {
	sortItemsDesc(allArchived)
	var b strings.Builder
	b.WriteString("# Projects\n\n")
	b.WriteString("> Auto-generated review & governance view. Write new requests freely in `new.md`; Inbox organizes tasks and assets here automatically.\n\n")

	if len(projects) == 0 {
		b.WriteString("_No projects yet._\n")
	} else {
		b.WriteString("## Overview\n\n")
		b.WriteString("| Project | Active | Archived | Artifacts | Knowledge |\n|---|---:|---:|---:|---:|\n")
		for _, name := range projects {
			active, archived := 0, 0
			for _, item := range byProject[name] {
				if item.task.Status == "closed" {
					archived++
				} else {
					active++
				}
			}
			dir := p.Project(name)
			art := countRegularFiles(filepath.Join(dir, "artifacts"))
			know := countRegularFiles(filepath.Join(dir, "knowledge"))
			fmt.Fprintf(&b, "| [%s](%s/INDEX.md) | %d | %d | %d | %d |\n",
				escapeMDLabel(name), encodeMDTarget(name), active, archived, art, know)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Recent Archive\n\n")
	if len(allArchived) == 0 {
		b.WriteString("_No archived tasks yet._\n")
	} else {
		limit := len(allArchived)
		if limit > 30 {
			limit = 30
		}
		b.WriteString("| Date | Project | Task | Summary |\n|---|---|---|---|\n")
		for _, item := range allArchived[:limit] {
			var link string
			if runtime.GOOS != "windows" && item.archiveRel != "" {
				rel := item.project + "/" + item.archiveRel
				link = fmt.Sprintf("[%s](%s)", escapeMDLabel(item.displayName), encodeMDTarget(rel))
			} else {
				link = relativeMarkdownLink(p.ProjectsDir(), filepath.Join(item.task.Path, "receipt.md"), item.displayName)
			}
			fmt.Fprintf(&b, "| %s | [%s](%s/INDEX.md) | %s | %s |\n",
				item.when.Format("2006-01-02"), escapeMDLabel(item.project), encodeMDTarget(item.project), link, escapeMDCell(item.summary))
		}
	}

	return writeIfChanged(filepath.Join(p.ProjectsDir(), "INDEX.md"), []byte(b.String()))
}

func writeIfChanged(path string, content []byte) error {
	if prev, err := os.ReadFile(path); err == nil && bytes.Equal(prev, content) {
		return nil
	}
	return AtomicWrite(path, content, 0644)
}

func discoverProjectNames(p Paths, tasks []Task) []string {
	seen := map[string]bool{}
	for _, t := range tasks {
		seen[NormalizeProject(t.Meta.Project)] = true
	}
	if entries, err := os.ReadDir(p.ProjectsDir()); err == nil {
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && SafeProjectName(e.Name()) {
				seen[e.Name()] = true
			}
		}
	}
	if raw, err := os.ReadFile(p.Config()); err == nil {
		var cfg struct {
			Projects map[string]string `json:"projects"`
		}
		if json.Unmarshal(raw, &cfg) == nil {
			for name := range cfg.Projects {
				if SafeProjectName(name) {
					seen[name] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i] == DefaultProjectDir && out[j] != DefaultProjectDir {
			return false
		}
		if out[j] == DefaultProjectDir && out[i] != DefaultProjectDir {
			return true
		}
		return out[i] < out[j]
	})
	return out
}

func archiveSlug(task Task) string {
	if SafeID(task.Meta.Title) {
		return task.Meta.Title
	}
	return task.ID
}

func taskDisplayTitle(task Task) string {
	if strings.TrimSpace(task.Meta.Title) != "" {
		return strings.TrimSpace(task.Meta.Title)
	}
	if raw, err := os.ReadFile(filepath.Join(task.Path, "request.md")); err == nil {
		_, body := ReadDocument(string(raw))
		body = searchComments.ReplaceAllString(body, "")
		for _, line := range strings.Split(body, "\n") {
			if clean := searchPlain(strings.TrimLeft(strings.TrimSpace(line), "#- ")); clean != "" {
				return searchClip(clean, 60)
			}
		}
	}
	return task.ID
}

func taskSummaryLine(task Task) string {
	if raw, err := os.ReadFile(filepath.Join(task.Path, "receipt.md")); err == nil {
		_, body := ReadDocument(string(raw))
		body, _ = SplitAnswer(body)
		body = searchSession.ReplaceAllString(body, "")
		body = searchComments.ReplaceAllString(body, "")
		for _, line := range strings.Split(body, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "---") || strings.HasPrefix(trimmed, ">") {
				continue
			}
			clean := searchPlain(strings.TrimLeft(trimmed, "-* "))
			if clean != "" {
				return searchClip(clean, 100)
			}
		}
	}
	return ""
}

func taskTimestamp(task Task) time.Time {
	for _, candidate := range []string{task.Meta.Updated, task.Meta.Started} {
		if candidate == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, candidate); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339Nano, candidate); err == nil {
			return t
		}
	}
	if info, err := os.Stat(filepath.Join(task.Path, "receipt.md")); err == nil {
		return info.ModTime()
	}
	return time.Now()
}

func sortItemsDesc(items []projectTaskItem) {
	sort.Slice(items, func(i, j int) bool {
		if !items[i].when.Equal(items[j].when) {
			return items[i].when.After(items[j].when)
		}
		return items[i].task.ID < items[j].task.ID
	})
}

func countRegularFiles(dir string) int {
	count := 0
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "_archive" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasPrefix(d.Name(), ".") {
			count++
		}
		return nil
	})
	return count
}

func listRelativeFiles(dir, base string, limit int) []string {
	type fileEntry struct {
		rel string
		mod time.Time
	}
	var found []fileEntry
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "_archive" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return nil
		}
		var mod time.Time
		if info, infoErr := d.Info(); infoErr == nil {
			mod = info.ModTime()
		}
		found = append(found, fileEntry{rel: filepath.ToSlash(rel), mod: mod})
		return nil
	})
	sort.Slice(found, func(i, j int) bool {
		if !found[i].mod.Equal(found[j].mod) {
			return found[i].mod.After(found[j].mod)
		}
		return found[i].rel < found[j].rel
	})
	if len(found) > limit {
		found = found[:limit]
	}
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = f.rel
	}
	return out
}

func relativeMarkdownLink(fromDir, targetPath, label string) string {
	rel, err := filepath.Rel(fromDir, targetPath)
	if err != nil {
		return FileLink(targetPath)
	}
	return fmt.Sprintf("[%s](%s)", escapeMDLabel(label), encodeMDTarget(filepath.ToSlash(rel)))
}

func encodeMDTarget(rel string) string {
	target := (&url.URL{Path: rel}).String()
	return strings.NewReplacer("(", "%28", ")", "%29").Replace(target)
}

func escapeMDLabel(s string) string {
	return strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ", "|", "\\|").Replace(s)
}

func escapeMDCell(s string) string {
	return strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ").Replace(s)
}
