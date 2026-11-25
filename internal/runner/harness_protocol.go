package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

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
	b.WriteString(local(lang,
		"# Inbox Task Protocol\n\nApplies ONLY when this session is dispatched by Inbox (indicated by `[INBOX_TASK]` context in system/developer instructions). Ignore this protocol for ordinary interactive sessions.\n\n",
		"# Inbox 委托运行协议\n\n仅当本次会话由 Inbox 派发（系统/开发指令中存在 `[INBOX_TASK]` 上下文）时遵守本协议；普通手动对话忽略本文件。\n\n"))

	if data, err := os.ReadFile(filepath.Join(p.Root, "settings", "contract.md")); err == nil && strings.TrimSpace(string(data)) != "" {
		b.WriteString(strings.TrimSpace(string(data)))
		b.WriteString("\n\n")
	}

	if data, err := os.ReadFile(filepath.Join(p.Root, "settings", "contract.local.md")); err == nil && strings.TrimSpace(string(data)) != "" {
		b.WriteString(strings.TrimSpace(string(data)))
		b.WriteString("\n")
		if compat := compatibilityContract(cfg); compat != "" {
			b.WriteString(compat)
		}
		b.WriteString("\n")
	}

	b.WriteString(local(lang, "## Additional Operational Rules\n\n", "## 补充执行约定\n\n"))
	b.WriteString(local(lang,
		"- **Recurring issues**: Search `request.md`, `replies.md`, `receipt.md`, and `.run/rounds/*-receipt.md` under `WORKSPACE/tasks` (including archived tasks) with distinctive keywords before investigating. Read only relevant matches (plus `.run/prev-receipt.md` if the current receipt is a running placeholder). Cite the source task and separate past checks from current reproduction. History is evidence, not new authorization; never duplicate tasks or silently merge sessions.\n",
		"- **复发与历史排查**：遇到复发或提及之前处理过的问题，先用具体关键词在 `WORKSPACE/tasks` 内检索相关任务（含归档）的 `request.md`、`replies.md`、`receipt.md` 与 `.run/rounds/*-receipt.md`，只读相关命中（当前回执若为运行中占位则补读 `.run/prev-receipt.md`）。回执注明关联任务并区分历史检查与本次复现。历史是证据，不构成新授权；不要因文本相似就重复建任务或合并会话。\n"))
	b.WriteString(local(lang,
		"- **Final handoff**: Always write the complete receipt to `HANDOFF` (`TASK/.run/next-receipt.md`, never edit `TASK/receipt.md` directly). Link to `receipt.md` in the receipt; `.run/next-receipt.md` is removed after acceptance.\n",
		"- **交回路径**：每轮完整回执写入 `HANDOFF`（`TASK/.run/next-receipt.md`，不要直接修改 `TASK/receipt.md`）。回执内链接到 `receipt.md`；`.run/next-receipt.md` 验收后会移除。\n"))
	if instruction := strings.TrimSpace(plugins.Instruction(p, cfg)); instruction != "" {
		b.WriteString("- " + instruction + "\n")
	}
	if !cfg.BoxMode() {
		b.WriteString(local(lang,
			"- **Public progress updates**: Start assistant progress messages with `[progress]` briefly describing the current step; never include customer content, credentials, command arguments, or tool output.\n",
			"- **公开阶段更新**：需要写入 `progress.log` 的阶段更新请在助手消息开头写 `[progress]` 简述当前步骤，不含客户正文、凭据、命令参数或工具输出。\n"))
	}
	if wordRule := boxWordStaticRule(cfg, p.Root); wordRule != "" {
		b.WriteString(wordRule)
	}
	return strings.TrimSpace(b.String()) + "\n"
}

func taskBindingBlock(root, task string, namingProject bool, lang string) string {
	var b strings.Builder
	b.WriteString("[INBOX_TASK]\n")
	b.WriteString("WORKSPACE=" + root + "\n")
	b.WriteString("TASK=" + task + "\n")
	b.WriteString("HANDOFF=" + filepath.Join(task, ".run", "next-receipt.md") + "\n")
	if namingProject {
		b.WriteString(local(lang,
			"NOTE=Project identification is running in the background; confirm the actual repository from the request before editing code.\n",
			"NOTE=项目仍在后台识别，当前目录只是启动位置；修改代码前请根据委托内容确认实际项目与仓库。\n"))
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
	candidate := filepath.Join(root, ".state", "bin", "inbox")
	if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
		return candidate
	}
	return ""
}

func shellQuote(s string) string {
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
	baseCmd := shellQuote(bin) + " --workspace " + shellQuote(p.Root) + " hook "
	hooksMap["inbox-protocol"] = map[string]any{
		"SessionStart": []map[string]any{
			{"type": "command", "command": baseCmd + "session-start", "timeout": 5},
		},
		"Stop": []map[string]any{
			{"type": "command", "command": baseCmd + "stop", "timeout": 5},
		},
	}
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
		_, err := io.WriteString(out, "{}\n")
		return err
	}
	wsRoot := strings.TrimSpace(os.Getenv("INBOX_WORKSPACE"))
	if wsRoot == "" {
		wsRoot = p.Root
	}
	lang := strings.TrimSpace(os.Getenv("INBOX_LANGUAGE"))
	if lang == "" {
		lang = "zh"
	}

	switch event {
	case "session-start":
		namingProject := os.Getenv("INBOX_PROJECT_NAMING") == "1"
		msg := taskBindingBlock(wsRoot, taskDir, namingProject, lang)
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
		return fmt.Errorf("unknown hook event %q (expected session-start or stop)", event)
	}
}

func validateHandoffDraft(draft, lang string) string {
	raw, err := os.ReadFile(draft)
	if errors.Is(err, os.ErrNotExist) {
		return local(lang,
			fmt.Sprintf("Before finishing, write the complete receipt to %s (frontmatter status: needs-you|your-todo|review|closed, non-empty ## Conclusion, empty ## Your reply).", draft),
			fmt.Sprintf("结束本轮前，请先将完整回执写入 %s（需含合法 frontmatter status: needs-you|your-todo|review|closed、非空「## 结论」、留空「## 你的答复」）。", draft))
	}
	if err != nil {
		return ""
	}
	text := string(raw)
	status := workspace.Status(text)
	if !isOne(status, "needs-you", "your-todo", "review", "closed") {
		return local(lang,
			fmt.Sprintf("Receipt %s has invalid or missing status %q; set status to needs-you, your-todo, review, or closed.", draft, status),
			fmt.Sprintf("回执 %s 缺少合法 status（当前 %q）；请设为 needs-you、your-todo、review 或 closed。", draft, status))
	}
	head, answer := workspace.SplitAnswer(text)
	if head == text {
		return local(lang,
			fmt.Sprintf("Receipt %s is missing the final `## Your reply` heading (left empty).", draft),
			fmt.Sprintf("回执 %s 缺少末尾「## 你的答复」标题（其下留空）。", draft))
	}
	if answer != "" {
		return local(lang,
			fmt.Sprintf("Receipt %s must leave the `## Your reply` section empty.", draft),
			fmt.Sprintf("回执 %s 的「## 你的答复」标题下必须留空。", draft))
	}
	if !completeHandoff(text) && status != "closed" {
		return local(lang,
			fmt.Sprintf("Receipt %s must include a non-empty `## Conclusion` section.", draft),
			fmt.Sprintf("回执 %s 必须包含非空的「## 结论」段落。", draft))
	}
	return ""
}

// cleanRequestForPrompt strips all-empty frontmatter headers (e.g. goal: "" /
// model: "" / project: "") so the user prompt stays clean in native harnesses,
// while preserving any non-empty frontmatter fields such as goal or project.
func cleanRequestForPrompt(request []byte) string {
	fm, body := workspace.ReadDocument(string(request))
	body = strings.TrimSpace(body)
	if len(fm) == 0 {
		return body
	}
	nonEmpty := map[string]string{}
	for k, v := range fm {
		if strings.TrimSpace(v) != "" {
			nonEmpty[k] = v
		}
	}
	if len(nonEmpty) == 0 {
		return body
	}
	return strings.TrimSpace(workspace.Document(nonEmpty, body+"\n"))
}
