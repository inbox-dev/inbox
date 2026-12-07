package runner

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
)

var (
	rawGoBuildRE = regexp.MustCompile(`(?i)\bgo\s+build\b`)
	mdLinkRE     = regexp.MustCompile(`\]\(([^)\s]+)\)`)
)

type preToolHookPayload struct {
	Cwd      string `json:"cwd"`
	ToolCall struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"toolCall"`
}

func checkPreToolGuardrails(rawIn []byte, wsRoot, taskDir, lang string) string {
	var payload preToolHookPayload
	if len(rawIn) == 0 || json.Unmarshal(rawIn, &payload) != nil {
		return ""
	}
	toolName := strings.ToLower(strings.TrimSpace(payload.ToolCall.Name))
	switch toolName {
	case "write_file", "edit_file", "replace_file_content", "write_to_file":
		return checkDirectReceiptEdit(payload.ToolCall.Args, payload.Cwd, wsRoot, taskDir, lang)
	case "run_command":
		return checkRawInboxBinaryBuild(payload.ToolCall.Args, lang)
	default:
		return ""
	}
}

func checkDirectReceiptEdit(args map[string]any, cwd, wsRoot, taskDir, lang string) string {
	rawPath := firstStringArg(args, "Path", "file_path", "path", "TargetFile")
	if rawPath == "" {
		return ""
	}
	target := rawPath
	if !filepath.IsAbs(target) && cwd != "" {
		target = filepath.Join(cwd, target)
	}
	target = filepath.Clean(target)
	taskReceipt := filepath.Clean(filepath.Join(taskDir, "receipt.md"))
	tasksRoot := filepath.Clean(filepath.Join(wsRoot, ".inbox", "tasks"))
	isOtherTaskReceipt := filepath.Base(target) == "receipt.md" && filepath.Dir(filepath.Dir(target)) == tasksRoot
	if target == taskReceipt || isOtherTaskReceipt {
		handoff := filepath.Join(taskDir, ".run", "next-receipt.md")
		return i18n.Tf(lang, "runner.hook.pre_tool_use.block_direct_receipt_edit", handoff)
	}
	return ""
}

func checkRawInboxBinaryBuild(args map[string]any, lang string) string {
	cmd := firstStringArg(args, "CommandLine", "command")
	if cmd == "" || strings.Contains(cmd, "deploy-local.sh") {
		return ""
	}
	if rawGoBuildRE.MatchString(cmd) && strings.Contains(cmd, ".inbox/state/bin/inbox") {
		return i18n.T(lang, "runner.hook.pre_tool_use.block_raw_go_build_bin")
	}
	return ""
}

func firstStringArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func validateHandoffLinks(text, wsRoot, draft, lang string) string {
	wsClean := filepath.ToSlash(filepath.Clean(wsRoot))
	wsFilePrefix := "file://" + wsClean + "/"
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range mdLinkRE.FindAllStringSubmatch(line, -1) {
			target := strings.Trim(m[1], "<>")
			if strings.HasPrefix(target, "../../") {
				return i18n.Tf(lang, "runner.hook.stop.invalid_relative_link", draft, target)
			}
			if wsClean != "" && strings.HasPrefix(target, wsFilePrefix) {
				return i18n.Tf(lang, "runner.hook.stop.workspace_file_uri", draft, target)
			}
		}
	}
	return ""
}

func writePreToolDeny(out io.Writer, reason string) error {
	data, err := json.Marshal(map[string]any{
		"decision": "deny",
		"reason":   reason,
	})
	if err != nil {
		return err
	}
	_, err = out.Write(append(data, '\n'))
	return err
}

func nativeSubagentBlockReason(wsRoot, lang, toolName string) string {
	bin := strings.TrimSpace(os.Getenv("INBOX_BIN"))
	if bin == "" {
		bin = resolveHookBinary(wsRoot)
	}
	if bin == "" {
		bin = "inbox"
	}
	subtaskCmd := quoteHookArg(bin, runtime.GOOS) + " --workspace " + quoteHookArg(wsRoot, runtime.GOOS) + " subtask"
	return i18n.Tf(lang, "runner.hook.pre_tool_use.block_native_subagent", toolName, subtaskCmd, subtaskCmd)
}
