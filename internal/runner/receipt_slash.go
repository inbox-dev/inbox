package runner

import (
	"fmt"
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func syncExpandedCommands(meta *workspace.Meta, cmds []string) {
	if len(cmds) > 0 {
		meta.ExpandedCommands = append([]string(nil), cmds...)
	}
}

func formatSlashModeSection(task string, cfg settings.Config, meta workspace.Meta) string {
	var b strings.Builder
	cmds := effectiveSlashCommands(meta)
	if len(cmds) > 0 {
		formatted := make([]string, 0, len(cmds))
		for _, c := range cmds {
			formatted = append(formatted, "`"+cleanInlineCode(c)+"`")
		}
		label := strings.Join(formatted, ", ")
		if meta.Steps > 0 {
			label += " · " + i18n.Tf(cfg.Language, "receipt.session.slash_steps", meta.Steps)
		}
		b.WriteString("- " + i18n.Tf(cfg.Language, "receipt.session.slash_mode", label) + "\n")
	}
	if swarm := formatSwarmSection(task, cfg.Language, meta); swarm != "" {
		b.WriteString(swarm)
	}
	return b.String()
}

func effectiveSlashCommands(meta workspace.Meta) []string {
	if len(meta.ExpandedCommands) > 0 {
		return meta.ExpandedCommands
	}
	if s := strings.TrimSpace(meta.ActiveSlash); s != "" {
		return []string{s}
	}
	return nil
}

func formatSwarmSection(task, lang string, meta workspace.Meta) string {
	if strings.TrimSpace(meta.SessionID) == "" || strings.TrimSpace(meta.Engine) == "" {
		return ""
	}
	adapter, ok := executors.Get(meta.Engine)
	if !ok {
		return ""
	}
	reader, ok := adapter.(executor.SwarmStateReader)
	if !ok {
		return ""
	}
	snap := reader.ReadSwarmState(meta.SessionID)
	if snap == nil {
		return ""
	}
	heading := snap.Title
	if heading == "" {
		heading = snap.Goal
	}
	if heading == "" {
		heading = fmt.Sprintf("%d workers", len(snap.Workers))
	}
	var links []string
	if snap.PlanPath != "" {
		links = append(links, labeledTaskLink(i18n.T(lang, "receipt.session.swarm_plan"), snap.PlanPath, task))
	}
	if snap.TranscriptPath != "" {
		links = append(links, labeledTaskLink(i18n.T(lang, "receipt.session.swarm_transcript"), snap.TranscriptPath, task))
	}
	var b strings.Builder
	line := "- " + i18n.Tf(lang, "receipt.session.swarm_heading", heading)
	if len(links) > 0 {
		line += "（" + strings.Join(links, " · ") + "）"
	}
	b.WriteString(line + "\n")
	if snap.Goal != "" && snap.Goal != heading {
		b.WriteString("  > " + snap.Goal + "\n")
	}
	for i, w := range snap.Workers {
		item := "`" + cleanInlineCode(w.Name) + "`"
		if w.Status != "" {
			item += " [" + w.Status + "]"
		}
		if w.Task != "" {
			item += " — " + w.Task
		}
		fmt.Fprintf(&b, "  %d. %s\n", i+1, item)
	}
	return b.String()
}
