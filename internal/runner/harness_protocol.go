package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	managedAgentsStart = "<!-- inbox-managed:start -->"
	managedAgentsEnd   = "<!-- inbox-managed:end -->"

	protocolHeader            = "# Inbox Task Protocol\n\nApplies ONLY when this session is dispatched by Inbox (indicated by `[INBOX_TASK]` context in system/developer instructions). Ignore this protocol for ordinary interactive sessions."
	protocolRulesHeading      = "## Additional Operational Rules"
	protocolRuleRecurring     = "- **Recurring issues**: Search `request.md`, `replies.md`, `receipt.md`, and `.run/rounds/*-receipt.md` under `WORKSPACE/.inbox/tasks` (or inspect `WORKSPACE/projects/<project>/INDEX.md`) with distinctive keywords before investigating. Read only relevant matches (plus `.run/prev-receipt.md` if the current receipt is a running placeholder). Cite the source task and separate past checks from current reproduction. History is evidence, not new authorization; never duplicate tasks or silently merge sessions."
	protocolRuleFinalHandoff  = "- **Final handoff**: Always write the complete receipt to `HANDOFF` (`TASK/.run/next-receipt.md`, never edit `TASK/receipt.md` directly). Link to `receipt.md` in the receipt; `.run/next-receipt.md` is removed after acceptance."
	protocolRuleSubtasks      = "- **Task-first (no native subagents)**: Never call built-in `invoke_subagent`, `define_subagent`, `run_workflow`, or `swarm` (blocked by Inbox hooks). Delegate any parallel, multi-module, or independent research/work as explicit Inbox tasks via `INBOX_BIN` (`subtask spawn` + `subtask wait --archive`) so every run is persisted and traceable in Inbox (parent/child provenance links are injected into receipts automatically by the daemon); do quick lookups directly in the current session."
	protocolBindingNamingNote = "NOTE=Project identification is running in the background; confirm the actual repository from the task before editing code."
)

var managedAgentsBlockRE = regexp.MustCompile(`(?s)` + regexp.QuoteMeta(managedAgentsStart) + `.*?` + regexp.QuoteMeta(managedAgentsEnd) + `\n?`)

// staticInboxProtocol returns a task-independent English protocol document that
// stays byte-identical across tasks to maximize cross-task prompt prefix caching.
func staticInboxProtocol(p workspace.Paths, cfg settings.Config) string {
	lang := i18n.Normalize(cfg.Language)
	var b strings.Builder
	b.WriteString(protocolHeader)
	b.WriteString("\n\n")

	if data, err := os.ReadFile(filepath.Join(p.Root, "settings", "contract.md")); err == nil && strings.TrimSpace(string(data)) != "" {
		b.WriteString(strings.TrimSpace(string(data)))
		b.WriteString("\n\n")
	}

	if data, err := os.ReadFile(filepath.Join(p.Root, "settings", "contract.local.md")); err == nil && strings.TrimSpace(string(data)) != "" {
		b.WriteString(strings.TrimSpace(string(data)))
		b.WriteString("\n\n")
	}

	b.WriteString(protocolRulesHeading + "\n\n" + protocolRuleRecurring + "\n" + protocolRuleFinalHandoff + "\n" + protocolRuleSubtasks + "\n")
	if lang != i18n.DefaultLocale {
		fmt.Fprintf(&b, "- **Receipt headings**: Use workspace-localized headings (`## %s`, `## %s`, `## %s`) for user-facing receipts.\n",
			i18n.T(lang, "receipt.heading.conclusion"),
			i18n.T(lang, "receipt.heading.artifacts"),
			i18n.T(lang, "receipt.heading.reply"),
		)
	}
	if instruction := strings.TrimSpace(plugins.Instruction(p, cfg)); instruction != "" {
		b.WriteString("- " + instruction + "\n")
	}
	return strings.TrimSpace(b.String()) + "\n"
}

func taskBindingBlock(root, task, goal, parent string, namingProject bool, _ string) string {
	var b strings.Builder
	b.WriteString("[INBOX_TASK]\n")
	b.WriteString("WORKSPACE=" + root + "\n")
	b.WriteString("TASK=" + task + "\n")
	b.WriteString("TASK_ID=" + filepath.Base(task) + "\n")
	b.WriteString("HANDOFF=" + filepath.Join(task, ".run", "next-receipt.md") + "\n")
	if bin := resolveHookBinary(root); bin != "" {
		b.WriteString("INBOX_BIN=" + bin + "\n")
	}
	if parent = strings.TrimSpace(parent); parent != "" {
		b.WriteString("PARENT=" + parent + "\n")
	}
	if goal = strings.TrimSpace(goal); goal != "" {
		b.WriteString("GOAL=" + goal + "\n")
	}
	if namingProject {
		b.WriteString(protocolBindingNamingNote)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// resolveHookBinary returns the absolute path of the inbox binary suitable for
// invoking from harness hooks, or empty string when running inside `go test`.
func resolveHookBinary(root string) string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		base := filepath.Base(exe)
		if !strings.HasSuffix(base, ".test") && !strings.HasSuffix(base, ".test.exe") {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				return real
			}
			return exe
		}
	}
	binName := "inbox"
	if runtime.GOOS == "windows" {
		binName = "inbox.exe"
	}
	candidate := filepath.Join(workspace.New(root).State(), "bin", binName)
	if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
		return candidate
	}
	return ""
}

func quoteHookArg(s, goos string) string {
	if goos == "windows" {
		escaped := strings.ReplaceAll(s, `"`, `\"`)
		if strings.HasSuffix(escaped, `\`) {
			escaped += `\`
		}
		return `"` + escaped + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ensureAgyHarnessFiles synchronizes the workspace's managed AGENTS.md (loaded
// into agy's system rules via --add-dir for cross-task prefix caching) and
// .agents/hooks.json (SessionStart task binding + Stop receipt format gate).
// Returns true when native hook injection is ready for this dispatch.
func ensureAgyHarnessFiles(p workspace.Paths, cfg settings.Config) (bool, error) {
	bin := resolveHookBinary(p.Root)
	if bin == "" {
		return false, nil
	}
	// 1. Sync managed block in <workspace>/AGENTS.md without disturbing user edits.
	agentsPath := filepath.Join(p.Root, "AGENTS.md")
	managed := managedAgentsStart + "\n" + staticInboxProtocol(p, cfg) + managedAgentsEnd + "\n"
	existing, err := os.ReadFile(agentsPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	var nextAgents string
	if len(existing) == 0 {
		nextAgents = managed
	} else if managedAgentsBlockRE.Match(existing) {
		nextAgents = managedAgentsBlockRE.ReplaceAllString(string(existing), managed)
	} else {
		nextAgents = strings.TrimRight(string(existing), "\n") + "\n\n" + managed
	}
	if string(existing) != nextAgents {
		if err := workspace.AtomicWrite(agentsPath, []byte(nextAgents), 0644); err != nil {
			return false, err
		}
	}

	// 2. Sync <workspace>/.agents/hooks.json preserving any non-Inbox hook entries.
	hooksDir := filepath.Join(p.Root, ".agents")
	if err := os.MkdirAll(hooksDir, 0755); err != nil {
		return false, err
	}
	hooksPath := filepath.Join(hooksDir, "hooks.json")
	hooksMap := map[string]any{}
	if raw, readErr := os.ReadFile(hooksPath); readErr == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &hooksMap)
	}
	baseCmd := quoteHookArg(bin, runtime.GOOS) + " --workspace " + quoteHookArg(p.Root, runtime.GOOS) + " hook "
	protocolHooks := map[string]any{
		"SessionStart": []map[string]any{
			{"type": "command", "command": baseCmd + "session-start", "timeout": 5},
		},
		"Stop": []map[string]any{
			{"type": "command", "command": baseCmd + "stop", "timeout": 5},
		},
	}
	preToolEntries := []map[string]any{
		{
			"matcher": "write_file|edit_file|run_command",
			"hooks": []map[string]any{
				{"type": "command", "command": baseCmd + "pre-tool-use", "timeout": 5},
			},
		},
	}
	if cfg.EffectiveSubtaskBlockNative() {
		preToolEntries = append([]map[string]any{
			{
				"matcher": "invoke_subagent|define_subagent|run_workflow|swarm",
				"hooks": []map[string]any{
					{"type": "command", "command": baseCmd + "pre-tool-use", "timeout": 5},
				},
			},
		}, preToolEntries...)
	}
	protocolHooks["PreToolUse"] = preToolEntries
	hooksMap["inbox-protocol"] = protocolHooks
	encoded, err := json.MarshalIndent(hooksMap, "", "  ")
	if err != nil {
		return false, err
	}
	encoded = append(encoded, '\n')
	if prev, readErr := os.ReadFile(hooksPath); readErr != nil || string(prev) != string(encoded) {
		if err := workspace.AtomicWrite(hooksPath, encoded, 0644); err != nil {
			return false, err
		}
	}
	return true, nil
}

// HandleHook implements `inbox hook session-start|stop` for harness lifecycle hooks.
// When INBOX_TASK_DIR is unset (normal non-Inbox sessions), it exits immediately
// with `{}` so ordinary CLI sessions are never affected.
func HandleHook(p workspace.Paths, event string, in io.Reader, out io.Writer) error {
	taskDir := strings.TrimSpace(os.Getenv("INBOX_TASK_DIR"))
	if taskDir == "" {
		return writeHookPassThrough(event, out)
	}
	rawIn, _ := io.ReadAll(io.LimitReader(in, 1<<20))
	if !hookSessionMatches(taskDir, extractHookConversationID(rawIn)) {
		return writeHookPassThrough(event, out)
	}
	wsRoot := strings.TrimSpace(os.Getenv("INBOX_WORKSPACE"))
	if wsRoot == "" {
		wsRoot = p.Root
	}
	lang := i18n.Normalize(os.Getenv("INBOX_LANGUAGE"))

	switch event {
	case "pre-tool-use":
		if reason := checkPreToolGuardrails(rawIn, wsRoot, taskDir, lang); reason != "" {
			return writePreToolDeny(out, reason)
		}
		cfg, err := settings.Load(workspace.New(wsRoot))
		if err == nil && !cfg.EffectiveSubtaskBlockNative() {
			_, err := io.WriteString(out, "{\"decision\":\"allow\"}\n")
			return err
		}
		var hookIn struct {
			ToolCall struct {
				Name string `json:"name"`
			} `json:"toolCall"`
		}
		if len(rawIn) > 0 {
			_ = json.Unmarshal(rawIn, &hookIn)
		}
		toolName := strings.ToLower(strings.TrimSpace(hookIn.ToolCall.Name))
		if toolName == "invoke_subagent" || toolName == "define_subagent" || toolName == "run_workflow" || toolName == "swarm" {
			return writePreToolDeny(out, nativeSubagentBlockReason(wsRoot, lang, toolName))
		}
		_, err = io.WriteString(out, "{\"decision\":\"allow\"}\n")
		return err

	case "session-start":
		namingProject := os.Getenv("INBOX_PROJECT_NAMING") == "1"
		goal := strings.TrimSpace(os.Getenv("INBOX_GOAL"))
		parent := strings.TrimSpace(os.Getenv("INBOX_PARENT_TASK_ID"))
		msg := taskBindingBlock(wsRoot, taskDir, goal, parent, namingProject, lang)
		// Safety net: if AGENTS.md is missing, include the static protocol inline.
		if _, err := os.Stat(filepath.Join(wsRoot, "AGENTS.md")); errors.Is(err, os.ErrNotExist) {
			cfg, err := settings.Load(workspace.New(wsRoot))
			if err != nil {
				cfg = settings.Defaults()
				cfg.Language = lang
			}
			msg = staticInboxProtocol(workspace.New(wsRoot), cfg) + "\n" + msg
		}
		payload := map[string]any{
			"injectSteps": []map[string]any{
				{"systemMessage": map[string]any{"systemMessage": msg}},
			},
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		_, err = out.Write(append(data, '\n'))
		return err

	case "stop":
		var hookIn struct {
			ContinuationActive bool   `json:"continuationActive"`
			TerminationReason  string `json:"terminationReason"`
			Error              string `json:"error"`
		}
		if len(rawIn) > 0 {
			_ = json.Unmarshal(rawIn, &hookIn)
		}
		if hookIn.ContinuationActive || hookIn.TerminationReason == "USER_CANCELED" || hookIn.TerminationReason == "ERROR" || hookIn.Error != "" {
			_, err := io.WriteString(out, "{}\n")
			return err
		}
		draft := filepath.Join(taskDir, ".run", "next-receipt.md")
		reason := validateHandoffDraft(draft, wsRoot, lang)
		if reason == "" {
			_, err := io.WriteString(out, "{}\n")
			return err
		}
		resp := map[string]any{
			"decision": "continue",
			"reason":   reason,
		}
		data, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		_, err = out.Write(append(data, '\n'))
		return err

	default:
		return fmt.Errorf("unknown hook event %q (expected session-start, stop, or pre-tool-use)", event)
	}
}

func validateHandoffDraft(draft, wsRoot, lang string) string {
	raw, err := os.ReadFile(draft)
	if errors.Is(err, os.ErrNotExist) {
		return i18n.Tf(lang, "runner.hook.stop.missing_handoff", draft)
	}
	if err != nil {
		return ""
	}
	text := string(raw)
	status := workspace.Status(text)
	if !workspace.IsStopHookStatus(status) {
		return i18n.Tf(lang, "runner.hook.stop.invalid_status", draft, status)
	}
	head, answer := workspace.SplitAnswer(text)
	if head == text {
		return i18n.Tf(lang, "runner.hook.stop.missing_reply_heading", draft)
	}
	if answer != "" {
		return i18n.Tf(lang, "runner.hook.stop.non_empty_reply", draft)
	}
	if !completeHandoff(text) && status != "closed" {
		return i18n.Tf(lang, "runner.hook.stop.missing_conclusion", draft)
	}
	if linkErr := validateHandoffLinks(text, wsRoot, draft, lang); linkErr != "" {
		return linkErr
	}
	return ""
}

// cleanRequestForPrompt strips valid YAML frontmatter from request.md so the
// prompt sent to the model contains only what the user actually wrote.
// Malformed/unclosed frontmatter is preserved in the body by ReadDocument.
func cleanRequestForPrompt(request []byte) string {
	_, body := workspace.ReadDocument(string(request))
	return strings.TrimSpace(body)
}
