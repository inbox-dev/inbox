package runner

import "strings"

func formatPinWorkflowPrompt(args string) string {
	var b strings.Builder
	b.WriteString("Standing Pin Workflow (`command: pin`):\n")
	b.WriteString("Manage Inbox's long-term standing anchors in WORKSPACE/projects/pins.md via the CLI (never hand-edit projects/pins.md).\n\n")
	b.WriteString("Steps:\n")
	b.WriteString("1. Inspect current pins via `$INBOX_BIN --workspace \"$WORKSPACE\" pin list` and check registered project keys in `WORKSPACE/settings/config.json`.\n")
	b.WriteString("2. Understand the user's input below (including any linked/attached spreadsheet, PDF, or document).\n")
	b.WriteString("3. Apply the change using the standard CLI:\n")
	b.WriteString("   - **Remove / unpin**: run `$INBOX_BIN --workspace \"$WORKSPACE\" pin remove --id <id>`.\n")
	b.WriteString("   - **Add / update**:\n")
	b.WriteString("     - If the input includes a large or multi-section reference (e.g., spreadsheet, roadmap, multi-page spec), distill a clean, structured Markdown master document under `WORKSPACE/projects/<project>/artifacts/<slug>.md` (overwrite in place when updating) and pass `--source \"/projects/<project>/artifacts/<slug>.md\"`; otherwise point `--source` to the existing deliverable or `/.inbox/tasks/<TASK_ID>/receipt.md`.\n")
	b.WriteString("     - Choose `--scope`: list all sibling registered project keys from `config.json` belonging to that work/product domain (hard firewall against cross-contamination), or omit `--scope` ONLY for universal/personal principles.\n")
	b.WriteString("     - Reuse an existing `--id` when updating the same topic instead of creating duplicates.\n")
	b.WriteString("     - Write via `$INBOX_BIN --workspace \"$WORKSPACE\" pin upsert --id <slug> [--scope \"p1,p2\"] --when \"<alignment/trigger situations>\" --what \"<one concise high-signal sentence>\" --source \"<workspace-relative path>\"`.\n")
	b.WriteString("4. Reply concisely with the updated/removed pin ID, its `scope` (confirming zero cross-talk), 1-line summary, and clickable links to `WORKSPACE/projects/pins.md` and any distilled artifact so the user can review and confirm.")
	if trimmed := strings.TrimSpace(args); trimmed != "" {
		b.WriteString("\n\nUser input:\n" + trimmed)
	}
	return b.String()
}

func formatIdeaWorkflowPrompt(args string) string {
	var b strings.Builder
	b.WriteString("Trigger Idea Workflow (`command: idea`):\n")
	b.WriteString("Manage Inbox's ephemeral trigger ideas in WORKSPACE/projects/ideas.md via the CLI (never hand-edit ideas.md).\n\n")
	b.WriteString("Steps:\n")
	b.WriteString("1. Inspect active ideas via `$INBOX_BIN --workspace \"$WORKSPACE\" idea list` and check registered projects in `WORKSPACE/settings/config.json`.\n")
	b.WriteString("2. Understand the user's input below (capture/update an idea, or retire one that shipped/is obsolete).\n")
	b.WriteString("3. Apply via CLI:\n")
	b.WriteString("   - **Retire**: run `$INBOX_BIN --workspace \"$WORKSPACE\" idea retire --id <id> --status graduated|obsolete|merged`.\n")
	b.WriteString("   - **Add / update**: reuse an existing `--id` if same topic; run `$INBOX_BIN --workspace \"$WORKSPACE\" idea upsert --id <slug> [--project <proj>] --when \"<semantic recall situations>\" --what \"<one concise sentence>\" --source \"/.inbox/tasks/<TASK_ID>/receipt.md\"`.\n")
	b.WriteString("4. Reply in 2-3 concise lines confirming what was saved or retired, with a link to `WORKSPACE/projects/ideas.md`.")
	if trimmed := strings.TrimSpace(args); trimmed != "" {
		b.WriteString("\n\nUser input:\n" + trimmed)
	}
	return b.String()
}
