package workspace

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

func scheduleReportLink(p Paths, style string, item projectTaskItem) string {
	label := item.task.ID
	if item.task.Status == "closed" {
		if item.archiveRel != "" {
			return fmt.Sprintf("[%s](%s)", escapeMDLabel(label), encodeMDTarget(item.project+"/"+item.archiveRel))
		}
		return relativeMarkdownLink(p.ProjectsDir(), filepath.Join(item.task.Path, "receipt.md"), label)
	}
	target := ViewTarget(p, style, item.task.ID, item.task.Status, item.task.Meta)
	return relativeMarkdownLink(p.ProjectsDir(), target, label)
}

func writeSchedulesIndex(p Paths, style string, items []projectTaskItem) error {
	bySchedule := map[string][]projectTaskItem{}
	for _, item := range items {
		sched := strings.TrimSpace(item.task.Meta.Schedule)
		if sched == "" {
			continue
		}
		bySchedule[sched] = append(bySchedule[sched], item)
	}
	names := make([]string, 0, len(bySchedule))
	for name := range bySchedule {
		sortItemsDesc(bySchedule[name])
		names = append(names, name)
	}
	sort.Strings(names)

	var b strings.Builder
	b.WriteString("# Scheduled Reports\n\n")
	b.WriteString("> Auto-generated index of scheduled task runs (including `QUIET` archived runs). Back to [Projects](INDEX.md).\n\n")

	if len(names) == 0 {
		b.WriteString("_No scheduled task runs yet._\n")
		return writeIfChanged(filepath.Join(p.ProjectsDir(), "SCHEDULES.md"), []byte(b.String()))
	}

	b.WriteString("## Latest Runs\n\n")
	b.WriteString("| Schedule | Updated | Status | Report | Summary |\n|---|---|---|---|---|\n")
	for _, name := range names {
		latest := bySchedule[name][0]
		fmt.Fprintf(&b, "| `%s` | %s | `%s` | %s | %s |\n",
			escapeMDCell(name),
			latest.when.Format("2006-01-02 15:04"),
			latest.task.Status,
			scheduleReportLink(p, style, latest),
			escapeMDCell(latest.summary))
	}
	b.WriteString("\n## Recent History\n")
	for _, name := range names {
		runs := bySchedule[name]
		if len(runs) > 5 {
			runs = runs[:5]
		}
		fmt.Fprintf(&b, "\n### %s\n\n", escapeMDCell(name))
		b.WriteString("| Updated | Status | Report | Summary |\n|---|---|---|---|\n")
		for _, item := range runs {
			fmt.Fprintf(&b, "| %s | `%s` | %s | %s |\n",
				item.when.Format("2006-01-02 15:04"),
				item.task.Status,
				scheduleReportLink(p, style, item),
				escapeMDCell(item.summary))
		}
	}
	return writeIfChanged(filepath.Join(p.ProjectsDir(), "SCHEDULES.md"), []byte(b.String()))
}
