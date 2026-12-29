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

	protocolHeader        = "# Inbox Task Protocol\n\nApplies ONLY when this session is dispatched by Inbox (indicated by `[INBOX_TASK]` context in system/developer instructions). Ignore this protocol for ordinary interactive sessions."
	protocolRulesHeading  = "## Additional Operational Rules"
	protocolRuleRecurring = "- **Recurring issues**: Search `request.md`, `replies.md`, `receipt.md`, and `.run/rounds/*-receipt.md` under `WORKSPACE/.inbox/tasks` (or inspect `WORKSPACE/projects/<project>/INDEX.md`) with distinctive keywords before investigating. Read only relevant matches (plus `.run/prev-receipt.md` if the current receipt is a running placeholder). Cite the source task and separate past checks from current reproduction. History is evidence, not new authorization; never duplicate tasks or silently merge sessions."
	protocolRuleSubtasks  = "- **Task-first (no native subagents)**: Never call built-in `invoke_subagent`, `define_subagent`, `run_workflow`, or `swarm` (blocked by Inbox hooks). Delegate any parallel, multi-module, or independent research/work as explicit Inbox tasks via `INBOX_BIN` (`subtask spawn` + `subtask wait --archive`) so every run is persisted and traceable in Inbox (parent/child provenance links are injected into receipts automatically by the daemon); do quick lookups directly in the current session."
)

var managedAgentsBlockRE = regexp.MustCompile(`(?s)` + regexp.QuoteMeta(managedAgentsStart) + `.*?` + regexp.QuoteMeta(managedAgentsEnd) + `\n?`)

// staticInboxProtocol returns a task-independent English protocol document that
// stays byte-identical across tasks to maximize cross-task prompt prefix caching.
func staticInboxProtocol(p workspace.Paths, cfg settings.Config) string {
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

	b.WriteString(protocolRulesHeading + "\n\n" + protocolRuleRecurring + "\n" + formatProtocolRuleSubtasks(cfg) + "\n")
	if instruction := strings.TrimSpace(plugins.Instruction(p, cfg)); instruction != "" {
		b.WriteString("- " + instruction + "\n")
	}
	return strings.TrimSpace(b.String()) + "\n"
}

func formatProtocolRuleSubtasks(cfg settings.Config) string {
	allowed := cfg.EffectiveSubtaskAllowNativeTypes()
	if len(allowed) == 0 {
		return protocolRuleSubtasks
	}
	quoted := make([]string, len(allowed))
	for i, name := range allowed {
		quoted[i] = "`" + name + "`"
	}
	return "- **Task-first (no native subagents)**: Never call built-in `invoke_subagent`, `define_subagent`, `run_workflow`, or `swarm` (blocked by Inbox hooks), except allowlisted capability-only `invoke_subagent` types (" + strings.Join(quoted, ", ") + "). Delegate any parallel, multi-module, or independent research/work as explicit Inbox tasks via `INBOX_BIN` (`subtask spawn` + `subtask wait --archive`) so every run is persisted and traceable in Inbox (parent/child provenance links are injected into receipts automatically by the daemon); do quick lookups directly in the current session."
}

func taskBindingBlock(root, task, goal, parent, _ string) string {
	var b strings.Builder
	b.WriteString("[INBOX_TASK]\n")
	b.WriteString("WORKSPACE=" + root + "\n")
	b.WriteString("TASK=" + task + "\n")
	b.WriteString("TASK_ID=" + filepath.Base(task) + "\n")
	if bin := resolveHookBinary(root); bin != "" {
		b.WriteString("INBOX_BIN=" + bin + "\n")
	}
	if parent = strings.TrimSpace(parent); parent != "" {
		b.WriteString("PARENT=" + parent + "\n")
	}
	if goal = strings.TrimSpace(goal); goal != "" {
		b.WriteString("GOAL=" + goal + "\n")
	}
	return strings.TrimSpace(b.String())
}

func taskStartBlock(root, task, goal, parent, lang string, resume bool) string {
	base := taskBindingBlock(root, task, goal, parent, lang)
	if pinned := pinnedAnchorsBlock(root, task, resume); pinned != "" {
		base += "\n\n" + pinned
	}
	if related := relatedIdeasBlock(root, task, resume); related != "" {
		base += "\n\n" + related
	}
	return base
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

// syncManagedAgentsMD refreshes the Inbox-managed protocol block inside
// <workspace>/AGENTS.md without disturbing user edits outside the markers.
// When createIfMissing is false, it only updates an existing AGENTS.md that
// already carries an Inbox-managed block (avoiding creating AGENTS.md for
// non-agy workspaces).
func syncManagedAgentsMD(p workspace.Paths, cfg settings.Config, createIfMissing bool) error {
	agentsPath := filepath.Join(p.Root, "AGENTS.md")
	existing, err := os.ReadFile(agentsPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !createIfMissing {
			return nil
		}
	}
	hasManagedBlock := managedAgentsBlockRE.Match(existing)
	if !createIfMissing && !hasManagedBlock {
		return nil
	}
	managed := managedAgentsStart + "\n" + staticInboxProtocol(p, cfg) + managedAgentsEnd + "\n"
	var nextAgents string
	switch {
	case len(existing) == 0:
		nextAgents = managed
	case hasManagedBlock:
		nextAgents = managedAgentsBlockRE.ReplaceAllLiteralString(string(existing), managed)
	default:
		nextAgents = strings.TrimRight(string(existing), "\n") + "\n\n" + managed
	}
	if string(existing) != nextAgents {
		return workspace.AtomicWrite(agentsPath, []byte(nextAgents), 0644)
	}
	return nil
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
	if err := syncManagedAgentsMD(p, cfg, true); err != nil {
		return false, err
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
		return handlePreToolUseHook(rawIn, wsRoot, taskDir, lang, out)

	case "session-start":
		goal := strings.TrimSpace(os.Getenv("INBOX_GOAL"))
		parent := strings.TrimSpace(os.Getenv("INBOX_PARENT_TASK_ID"))
		resume := strings.TrimSpace(os.Getenv("INBOX_SESSION_ID")) != ""
		msg := taskStartBlock(wsRoot, taskDir, goal, parent, lang, resume)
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
		// Receipt formatting, artifact extraction, link normalization, and status
		// classification happen automatically on write-back; never block stop.
		_, err := io.WriteString(out, "{}\n")
		return err

	default:
		return fmt.Errorf("unknown hook event %q (expected session-start, stop, or pre-tool-use)", event)
	}
}

func handlePreToolUseHook(rawIn []byte, wsRoot, taskDir, lang string, out io.Writer) error {
	if reason := checkPreToolGuardrails(rawIn, wsRoot, taskDir, lang); reason != "" {
		return writePreToolDeny(out, reason)
	}
	cfg, err := settings.Load(workspace.New(wsRoot))
	if err != nil {
		cfg = settings.Defaults()
	}
	if !cfg.EffectiveSubtaskBlockNative() {
		_, err = io.WriteString(out, "{\"decision\":\"allow\"}\n")
		return err
	}
	var hookIn preToolHookPayload
	if len(rawIn) > 0 {
		_ = json.Unmarshal(rawIn, &hookIn)
	}
	toolName := strings.ToLower(strings.TrimSpace(hookIn.ToolCall.Name))
	if toolName == "swarm" && strings.TrimSpace(os.Getenv("INBOX_ALLOW_NATIVE_SWARM")) == "1" {
		_, err = io.WriteString(out, "{\"decision\":\"allow\"}\n")
		return err
	}
	if toolName == "invoke_subagent" {
		subagentType := firstStringArg(hookIn.ToolCall.Args, "TypeName", "typeName", "type_name", "type")
		if cfg.AllowsNativeSubagentType(subagentType) {
			_, err = io.WriteString(out, "{\"decision\":\"allow\"}\n")
			return err
		}
	}
	if toolName == "invoke_subagent" || toolName == "define_subagent" || toolName == "run_workflow" || toolName == "swarm" {
		return writePreToolDeny(out, nativeSubagentBlockReason(wsRoot, lang, toolName))
	}
	_, err = io.WriteString(out, "{\"decision\":\"allow\"}\n")
	return err
}

// cleanRequestForPrompt strips valid YAML frontmatter from request.md so the
// prompt sent to the model contains only what the user actually wrote.
// Malformed/unclosed frontmatter is preserved in the body by ReadDocument.
func cleanRequestForPrompt(request []byte) string {
	_, body := workspace.ReadDocument(string(request))
	return strings.TrimSpace(body)
}
