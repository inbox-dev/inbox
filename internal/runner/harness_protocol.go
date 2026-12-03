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
)

var managedAgentsBlockRE = regexp.MustCompile(`(?s)` + regexp.QuoteMeta(managedAgentsStart) + `.*?` + regexp.QuoteMeta(managedAgentsEnd) + `\n?`)

// staticInboxProtocol returns a task-independent protocol document that stays
// byte-identical across tasks to maximize cross-task prompt prefix caching.
func staticInboxProtocol(p workspace.Paths, cfg settings.Config) string {
	lang := cfg.Language
	var b strings.Builder
	b.WriteString(i18n.T(lang, "runner.protocol.header"))
	b.WriteString("\n\n")

	if data, err := os.ReadFile(filepath.Join(p.Root, "settings", "contract.md")); err == nil && strings.TrimSpace(string(data)) != "" {
		b.WriteString(strings.TrimSpace(string(data)))
		b.WriteString("\n\n")
	}

	if data, err := os.ReadFile(filepath.Join(p.Root, "settings", "contract.local.md")); err == nil && strings.TrimSpace(string(data)) != "" {
		b.WriteString(strings.TrimSpace(string(data)))
		b.WriteString("\n\n")
	}

	b.WriteString(i18n.T(lang, "runner.protocol.additional_rules_heading"))
	b.WriteString("\n\n")
	b.WriteString(i18n.T(lang, "runner.protocol.rule.recurring_issues"))
	b.WriteString("\n")
	b.WriteString(i18n.T(lang, "runner.protocol.rule.final_handoff"))
	b.WriteString("\n")
	b.WriteString(i18n.T(lang, "runner.protocol.rule.subtasks"))
	b.WriteString("\n")
	if instruction := strings.TrimSpace(plugins.Instruction(p, cfg)); instruction != "" {
		b.WriteString("- " + instruction + "\n")
	}
	return strings.TrimSpace(b.String()) + "\n"
}

func taskBindingBlock(root, task, goal, parent string, namingProject bool, lang string) string {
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
		b.WriteString(i18n.T(lang, "runner.protocol.binding.naming_note"))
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
	if cfg.EffectiveSubtaskBlockNative() {
		protocolHooks["PreToolUse"] = []map[string]any{
			{
				"matcher": "invoke_subagent|define_subagent|run_workflow",
				"hooks": []map[string]any{
					{"type": "command", "command": baseCmd + "pre-tool-use", "timeout": 5},
				},
			},
		}
	}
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
		if event == "pre-tool-use" {
			_, err := io.WriteString(out, "{\"decision\":\"allow\"}\n")
			return err
		}
		_, err := io.WriteString(out, "{}\n")
		return err
	}
	wsRoot := strings.TrimSpace(os.Getenv("INBOX_WORKSPACE"))
	if wsRoot == "" {
		wsRoot = p.Root
	}
	lang := i18n.Normalize(os.Getenv("INBOX_LANGUAGE"))

	switch event {
	case "pre-tool-use":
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
		if raw, err := io.ReadAll(io.LimitReader(in, 1<<20)); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &hookIn)
		}
		toolName := strings.ToLower(strings.TrimSpace(hookIn.ToolCall.Name))
		if toolName == "invoke_subagent" || toolName == "define_subagent" || toolName == "run_workflow" {
			bin := strings.TrimSpace(os.Getenv("INBOX_BIN"))
			if bin == "" {
				bin = resolveHookBinary(wsRoot)
			}
			if bin == "" {
				bin = "inbox"
			}
			subtaskCmd := quoteHookArg(bin, runtime.GOOS) + " --workspace " + quoteHookArg(wsRoot, runtime.GOOS) + " subtask"
			reason := i18n.Tf(lang, "runner.hook.pre_tool_use.block_native_subagent", toolName, subtaskCmd, subtaskCmd)
			resp := map[string]any{
				"decision": "deny",
				"reason":   reason,
			}
			data, err := json.Marshal(resp)
			if err != nil {
				return err
			}
			_, err = out.Write(append(data, '\n'))
			return err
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
		if raw, err := io.ReadAll(io.LimitReader(in, 1<<20)); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &hookIn)
		}
		if hookIn.ContinuationActive || hookIn.TerminationReason == "USER_CANCELED" || hookIn.TerminationReason == "ERROR" || hookIn.Error != "" {
			_, err := io.WriteString(out, "{}\n")
			return err
		}
		draft := filepath.Join(taskDir, ".run", "next-receipt.md")
		reason := validateHandoffDraft(draft, lang)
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

func validateHandoffDraft(draft, lang string) string {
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
	return ""
}

// cleanRequestForPrompt strips valid YAML frontmatter from request.md so the
// prompt sent to the model contains only what the user actually wrote.
// Malformed/unclosed frontmatter is preserved in the body by ReadDocument.
func cleanRequestForPrompt(request []byte) string {
	_, body := workspace.ReadDocument(string(request))
	return strings.TrimSpace(body)
}
