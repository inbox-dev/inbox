package workspace

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ViewProjector publishes navigation links for stable task data.
type ViewProjector interface {
	Sync(Paths) error
}

// ViewNames maps active work-view task states to top-level navigation directories.
// Default ("natural") uses action -> doing -> done -> later alphabetical order so
// work buckets naturally sort above projects/ (P) and settings/ (S) with zero numeric prefixes.
type ViewNames struct {
	Action string
	Doing  string
	Done   string
	Later  string
}

// ViewsForStyle returns navigation directory names for a configured view style.
func ViewsForStyle(style string) ViewNames {
	if style == "numbered" {
		return ViewNames{
			Action: "0-action",
			Doing:  "1-doing",
			Done:   "2-done",
			Later:  "3-later",
		}
	}
	return ViewNames{
		Action: "action",
		Doing:  "doing",
		Done:   "done",
		Later:  "later",
	}
}

func (v ViewNames) all() []string {
	return []string{v.Action, v.Doing, v.Done, v.Later}
}

// autoHideEmpty reports whether a work view directory should be removed when it
// has no tasks so the workspace root stays free of permanently empty buckets.
func (v ViewNames) autoHideEmpty(group string) bool {
	return group == v.Later
}

func (v ViewNames) groupFor(status, fault string) string {
	switch status {
	case "needs-you", "your-todo":
		return v.Action
	case "running":
		return v.Doing
	case "review":
		return v.Done
	case "later":
		return v.Later
	case "closed":
		return ""
	default:
		if fault != "" {
			return v.Action
		}
		return ""
	}
}

// AllViewDirs returns every work-view directory name across supported styles.
func AllViewDirs() []string {
	return []string{
		"action", "doing", "done", "later",
		"0-action", "1-doing", "2-done", "3-later",
	}
}

type PortableViewProjector struct {
	Style string
}

func (v PortableViewProjector) Sync(p Paths) error { return syncPortableViews(p, v.Style) }

// SyncViews mirrors receipt status into the top-level Work View and projects
// closed/active tasks into the project-based Review View (projects/).
// Canonical task files under .inbox/tasks/ never move.
func SyncViews(p Paths, style ...string) error {
	selected := ""
	if len(style) > 0 {
		selected = style[0]
	}
	return (PortableViewProjector{Style: selected}).Sync(p)
}

func viewLinkStem(task Task, counts map[string]int) string {
	name := task.ID
	if SafeID(task.Meta.Title) {
		name = task.Meta.Title
	}
	if counts[name] > 1 {
		name += "-" + task.ID
	}
	if task.Meta.Fault != "" {
		name = "error-" + name
	}
	return name
}

// ViewTarget returns the active navigation view file (hardlink or legacy symlink)
// for a task when it exists and matches the canonical receipt, falling back to
// .inbox/tasks/<id>/receipt.md.
func ViewTarget(p Paths, style, id, status string, meta Meta) string {
	receipt := filepath.Join(p.Task(id), "receipt.md")
	receiptInfo, err := os.Stat(receipt)
	if err != nil {
		return receipt
	}
	canonical, _ := filepath.EvalSymlinks(receipt)
	group := ViewsForStyle(style).groupFor(status, meta.Fault)
	if group != "" {
		candidates := []string{}
		addName := func(base string) {
			if meta.Fault != "" {
				candidates = append(candidates, "error-"+base+".md")
			}
			candidates = append(candidates, base+".md")
		}
		if SafeID(meta.Title) {
			addName(meta.Title)
			addName(meta.Title + "-" + id)
		}
		addName(id)
		for _, name := range candidates {
			candidate := filepath.Join(p.Root, group, name)
			if matchesReceiptView(candidate, receiptInfo, canonical) {
				return candidate
			}
		}
	}
	if status == "closed" {
		if archived := findArchiveView(p, meta.Project, receiptInfo, canonical); archived != "" {
			return archived
		}
	}
	return receipt
}

func receiptInfosFromStamps(tasks []Task, stamps []TaskStamp) map[string]os.FileInfo {
	receiptInfos := make(map[string]os.FileInfo, len(tasks))
	for i := range tasks {
		task := &tasks[i]
		if i < len(stamps) && stamps[i].ReceiptInfo != nil {
			receiptInfos[task.ID] = stamps[i].ReceiptInfo
			continue
		}
		if info, err := os.Stat(filepath.Join(task.Path, "receipt.md")); err == nil {
			receiptInfos[task.ID] = info
		}
	}
	return receiptInfos
}

// SyncViewsWithTasks mirrors Work View and Project Review View using a
// pre-loaded task snapshot and stat stamps, avoiding duplicate workspace scans.
func SyncViewsWithTasks(p Paths, style string, tasks []Task, stamps []TaskStamp) error {
	prevLinks := readViewLinks(p)
	nextLinks := map[string]string{}
	receiptInfos := receiptInfosFromStamps(tasks, stamps)
	var errs []error
	if err := syncWorkViews(p, style, tasks, receiptInfos, prevLinks, nextLinks); err != nil {
		errs = append(errs, err)
	}
	if err := syncProjectViews(p, style, tasks, receiptInfos, prevLinks, nextLinks); err != nil {
		errs = append(errs, err)
	}
	if !maps.Equal(prevLinks, nextLinks) {
		if err := writeViewLinks(p, nextLinks); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// SyncWorkViewsWithTasks updates only top-level work-view directories using a
// pre-loaded task snapshot, preserving existing project archive link hashes.
func SyncWorkViewsWithTasks(p Paths, style string, tasks []Task, stamps []TaskStamp) error {
	prevLinks := readViewLinks(p)
	nextLinks := map[string]string{}
	for k, v := range prevLinks {
		if strings.HasPrefix(k, "projects/") {
			nextLinks[k] = v
		}
	}
	receiptInfos := receiptInfosFromStamps(tasks, stamps)
	err := syncWorkViews(p, style, tasks, receiptInfos, prevLinks, nextLinks)
	if !maps.Equal(prevLinks, nextLinks) {
		if writeErr := writeViewLinks(p, nextLinks); writeErr != nil {
			return errors.Join(err, writeErr)
		}
	}
	return err
}

func syncPortableViews(p Paths, style string) error {
	tasks, stamps, err := ListWithStamps(p)
	if err != nil {
		return err
	}
	return SyncViewsWithTasks(p, style, tasks, stamps)
}

func syncWorkViews(p Paths, style string, tasks []Task, receiptInfos map[string]os.FileInfo, prevLinks, nextLinks map[string]string) error {
	active := ViewsForStyle(style)
	inactive := ViewsForStyle("numbered")
	if style == "numbered" {
		inactive = ViewsForStyle("natural")
	}
	wanted := map[string]string{}
	groupCount := map[string]int{}
	names := map[string]int{}
	for _, task := range tasks {
		name := task.ID
		if SafeID(task.Meta.Title) {
			name = task.Meta.Title
		}
		names[name]++
	}
	for _, task := range tasks {
		group := active.groupFor(task.Status, task.Meta.Fault)
		if group == "" {
			continue
		}
		stem := viewLinkStem(task, names)
		view := filepath.Join(p.Root, group, stem+".md")
		receipt := filepath.Join(task.Path, "receipt.md")
		wanted[view] = receipt
		groupCount[group]++
	}
	if err := ensureWorkViewDirs(p, active, groupCount); err != nil {
		return err
	}
	cleanupGroups := append([]string{"ongoing", "3-ongoing", "1-done", "2-later"}, inactive.all()...)
	activeSet := map[string]bool{}
	for _, g := range active.all() {
		activeSet[g] = true
	}
	relocateWorkViewLinks(p, active.all(), cleanupGroups, wanted, receiptInfos)

	for _, group := range active.all() {
		dir := filepath.Join(p.Root, group)
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := pruneViewDir(p, dir, wanted, receiptInfos, prevLinks); err != nil {
			return err
		}
		if active.autoHideEmpty(group) && groupCount[group] == 0 {
			if remaining, err := os.ReadDir(dir); err == nil && len(remaining) == 0 {
				_ = os.Remove(dir)
			}
		}
	}
	// Clean stale links from inactive view styles and retired names, removing empty dirs.
	for _, group := range cleanupGroups {
		if activeSet[group] {
			continue
		}
		dir := filepath.Join(p.Root, group)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := pruneViewDir(p, dir, wanted, receiptInfos, prevLinks); err != nil {
			return err
		}
		if remaining, err := os.ReadDir(dir); err == nil && len(remaining) == 0 {
			_ = os.Remove(dir)
		}
	}
	var errs []error
	paths := make([]string, 0, len(wanted))
	for path := range wanted {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if err := ensureViewLink(p, path, wanted[path], receiptInfos[filepath.Base(filepath.Dir(wanted[path]))], prevLinks, nextLinks, "navigation path"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func pruneViewDir(p Paths, dir string, wanted map[string]string, receiptInfos map[string]os.FileInfo, prevLinks map[string]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if _, ok := wanted[path]; ok {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if isManagedViewFile(p, path, info, receiptInfos, prevLinks) {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	return nil
}
