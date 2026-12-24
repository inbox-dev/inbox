package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var harnessExclusiveSlashCommands = map[string]bool{
	"goal":     true,
	"boost":    true,
	"browser":  true,
	"grill-me": true,
	"teamwork": true,
	"learn":    true,
	"schedule": true,
}

// parseLeadingSlashCommand extracts a leading `/command` token from the first
// non-empty line of text. Unix file paths like `/Users/foo/bar` are ignored
// because the first token contains an additional `/`.
func parseLeadingSlashCommand(text string) (name, args string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	end := strings.IndexFunc(trimmed, unicode.IsSpace)
	token := trimmed
	rest := ""
	if end >= 0 {
		token = trimmed[:end]
		rest = strings.TrimSpace(trimmed[end:])
	}
	rawName := token[1:]
	if !isValidSlashCommandName(rawName) {
		return "", "", false
	}
	return strings.ToLower(rawName), rest, true
}

func isValidSlashCommandName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if i == 0 && !isAlpha {
			return false
		}
		if isAlpha || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func routePromptSlashCommand(wsRoot, userText string, caps executor.Capabilities, lang string) (routed, activeSlash string, allowNativeSwarm bool, err error) {
	name, args, ok := parseLeadingSlashCommand(userText)
	if !ok {
		return userText, "", false, nil
	}
	switch name {
	case "pin":
		return formatPinWorkflowPrompt(args), "/pin", false, nil
	case "idea":
		return formatIdeaWorkflowPrompt(args), "/idea", false, nil
	}
	if caps.NativeSlashCommands {
		return userText, "/" + name, name == "swarm", nil
	}
	if skillPath := findWorkspaceSkillPath(wsRoot, name); skillPath != "" {
		return formatSkillFallbackPrompt(skillPath, args), "/" + name, false, nil
	}
	switch name {
	case "swarm":
		return formatSwarmSubtaskFallback(args), "/swarm", false, nil
	case "plan":
		return formatPlanFallback(args), "/plan", false, nil
	}
	if harnessExclusiveSlashCommands[name] {
		return "", "", false, fmt.Errorf("%s", i18n.Tf(lang, "runner.slash.unsupported", "/"+name))
	}
	return userText, "", false, nil
}

func findWorkspaceSkillPath(wsRoot, name string) string {
	if wsRoot == "" || !isValidSlashCommandName(name) {
		return ""
	}
	candidate := filepath.Join(wsRoot, "settings", "skills", name, "SKILL.md")
	if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
		return candidate
	}
	return ""
}

func formatSkillFallbackPrompt(skillPath, args string) string {
	header := fmt.Sprintf("Read and follow the skill instructions in %s before acting.", skillPath)
	if args == "" {
		return header
	}
	return header + "\n\n" + args
}

func formatSwarmSubtaskFallback(args string) string {
	header := "Parallelize this task using Inbox subtasks (`$INBOX_BIN spawn --id <slug> \"<prompt>\"` and `$INBOX_BIN wait --archive <id...>`) so each piece runs concurrently with full receipt traceability."
	if args == "" {
		return header
	}
	return header + "\n\n" + args
}

func formatPlanFallback(args string) string {
	header := "Plan mode: analyze the task and present a clear implementation plan first. Do not modify files until the user approves."
	if args == "" {
		return header
	}
	return header + "\n\n" + args
}

// injectProjectSwitchedNotice keeps leading `/command` at byte 0 when present
// so native print-mode slash expansion still triggers after a project switch.
func injectProjectSwitchedNotice(prompt, notice string) string {
	if _, _, ok := parseLeadingSlashCommand(prompt); ok {
		return strings.TrimRight(prompt, "\n") + "\n\n" + notice + "\n"
	}
	return notice + "\n\n" + prompt
}

func (s *Service) handleSlashReply(ctx context.Context, cfg settings.Config, t workspace.Task, meta *workspace.Meta, active *process, cmd replyCommand, priorPending string) (bool, error) {
	switch cmd {
	case cmdCompact:
		return true, s.handleCompactReply(ctx, cfg, t, meta, active, priorPending)
	case cmdModel:
		return true, s.handleModelSlashReply(cfg, t, meta, meta.LastAnswer, priorPending)
	case cmdEffort:
		return true, s.handleEffortSlashReply(cfg, t, meta, meta.LastAnswer, priorPending)
	default:
		return false, nil
	}
}

func (s *Service) handleCompactReply(ctx context.Context, cfg settings.Config, t workspace.Task, meta *workspace.Meta, active *process, priorPending string) error {
	meta.Pending = priorPending
	_ = workspace.WriteMeta(t.Path, *meta)
	if active != nil {
		s.interrupt(t.ID)
	}
	if strings.TrimSpace(meta.SessionID) == "" {
		return s.setStatus(t.Path, cfg, "needs-you", i18n.T(cfg.Language, "runner.slash.compact_no_session"))
	}
	engineName := meta.Engine
	if engineName == "" {
		engineName = cfg.DefaultExecutor
	}
	adapter, ok := executors.Get(engineName)
	if !ok {
		return s.setStatus(t.Path, cfg, "needs-you", i18n.T(cfg.Language, "runner.slash.compact_unsupported"))
	}
	compactor, ok := adapter.(executor.Compactor)
	if !ok {
		return s.setStatus(t.Path, cfg, "needs-you", i18n.T(cfg.Language, "runner.slash.compact_unsupported"))
	}
	args, ok := compactor.BuildCompactCommand(meta.SessionID)
	if !ok {
		return s.setStatus(t.Path, cfg, "needs-you", i18n.T(cfg.Language, "runner.slash.compact_no_session"))
	}
	command := cfg.Engines[engineName].Command
	if command == "" {
		command = engineName
	}
	binary, err := exec.LookPath(command)
	if err != nil {
		return s.setStatus(t.Path, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.slash.compact_failed", err.Error()))
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, binary, args...).CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return s.setStatus(t.Path, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.slash.compact_failed", detail))
	}
	return s.setStatus(t.Path, cfg, "needs-you", i18n.T(cfg.Language, "runner.slash.compact_done"))
}

func isValidModelSlashArg(s string) bool {
	if s == "" || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' && c != '/' && c != ':' && c != '@' {
			return false
		}
	}
	return true
}

func isValidEffortSlashArg(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func (s *Service) handleModelSlashReply(cfg settings.Config, t workspace.Task, meta *workspace.Meta, rawAnswer, priorPending string) error {
	_, arg, _ := parseLeadingSlashCommand(rawAnswer)
	meta.Pending = priorPending
	if arg == "" {
		_ = workspace.WriteMeta(t.Path, *meta)
		return s.setStatus(t.Path, cfg, "needs-you", i18n.T(cfg.Language, "runner.slash.model_usage"))
	}
	engineName := meta.Engine
	if engineName == "" {
		engineName = cfg.DefaultExecutor
	}
	newEngine, newModel, err := resolveExecutorModel(cfg, engineName, arg)
	if err != nil {
		_ = workspace.WriteMeta(t.Path, *meta)
		return s.setStatus(t.Path, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.model.invalid", err.Error()))
	}
	if adapter, ok := executors.Get(newEngine); ok {
		execCfg := cfg.Engines[newEngine].ExecutorConfig(cfg.Language)
		execCfg.Model = newModel
		execCfg.Effort = meta.Effort
		if err := adapter.ValidateConfig(execCfg); err != nil {
			_ = workspace.WriteMeta(t.Path, *meta)
			return s.setStatus(t.Path, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.model.invalid", err.Error()))
		}
	}
	meta.Engine = newEngine
	meta.Model = newModel
	meta.ActiveModel = newModel
	meta.ReceiptEngine = newEngine
	meta.ReceiptModel = newModel
	if err := workspace.WriteMeta(t.Path, *meta); err != nil {
		return err
	}
	return s.setStatus(t.Path, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.slash.model_switched", newModel))
}

func (s *Service) handleEffortSlashReply(cfg settings.Config, t workspace.Task, meta *workspace.Meta, rawAnswer, priorPending string) error {
	_, arg, _ := parseLeadingSlashCommand(rawAnswer)
	meta.Pending = priorPending
	if arg == "" {
		_ = workspace.WriteMeta(t.Path, *meta)
		return s.setStatus(t.Path, cfg, "needs-you", i18n.T(cfg.Language, "runner.slash.effort_usage"))
	}
	engineName := meta.Engine
	if engineName == "" {
		engineName = cfg.DefaultExecutor
	}
	if adapter, ok := executors.Get(engineName); ok {
		if err := adapter.ValidateConfig(executor.Config{Effort: arg}); err != nil {
			_ = workspace.WriteMeta(t.Path, *meta)
			return s.setStatus(t.Path, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.model.invalid", err.Error()))
		}
	}
	meta.Effort = arg
	if err := workspace.WriteMeta(t.Path, *meta); err != nil {
		return err
	}
	return s.setStatus(t.Path, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.slash.effort_switched", arg))
}
