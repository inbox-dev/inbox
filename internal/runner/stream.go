package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func (s *Service) drain(task, engine string, pipe *os.File, state *eventState, replayUntil int64, configs ...settings.Config) {
	cfg := settings.Defaults()
	if len(configs) > 0 {
		cfg = configs[0]
	}
	reader := bufio.NewReaderSize(pipe, 64*1024)
	progState := newProgressState()
	adapter, ok := executors.Get(engine)
	if !ok {
		state.mu.Lock()
		state.failed = "unsupported executor " + engine
		state.mu.Unlock()
		return
	}
	turn := executor.TurnState{SessionID: state.session, Language: cfg.Language}
	var offset int64
	lastPersisted := replayUntil
	persistOffset := func() {
		if offset > lastPersisted {
			curr := offset
			updateTailState(task, state.roundID, func(ts *tailState) {
				if curr > ts.StreamOffset {
					ts.StreamOffset = curr
				}
			})
			lastPersisted = curr
		}
	}
	defer persistOffset()
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			if readErr == nil || line[len(line)-1] == '\n' {
				offset += int64(len(line))
				replaying := offset <= replayUntil
				trimmed := bytes.TrimRight(line, "\r\n")
				turn.ProgressLines = turn.ProgressLines[:0]
				if err := adapter.ParseStreamLine(trimmed, &turn); err == nil {
					state.mu.Lock()
					state.updateTurn(turn)
					state.mu.Unlock()
					entries, chat := extractProgressEvents(engine, trimmed, turn, progState)
					if !replaying {
						if err := writeProgressLog(task, entries); err != nil {
							slog.Warn("progress update failed", "task", filepath.Base(task), "error", err)
						}
						for _, message := range chat {
							if err := appendChat(task, "assistant", message); err != nil {
								slog.Warn("chat update failed", "task", filepath.Base(task), "error", err)
							}
						}
						if len(entries) > 0 || len(chat) > 0 {
							persistOffset()
						}
					}
				}
			}
		}
		if readErr == io.EOF {
			return
		}
		if readErr != nil {
			state.mu.Lock()
			state.failed = "stream read: " + readErr.Error()
			state.mu.Unlock()
			return
		}
	}
}

// progressSummary emits only opt-in public agent updates and tool state. Raw
// tool payloads, command arguments, and reasoning remain in the execution stream.
var sensitiveProgress = regexp.MustCompile(`(?i)(?:api[_ -]?key|access[_ -]?token|password|secret|credential|authorization|bearer|aws_access_key_id|AKIA[0-9A-Z]{16}|glpat-[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9_]{8,}|eyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+|[A-Za-z0-9_=-]{32,})`)

var boxSecretPattern = regexp.MustCompile(`(?i)(?:AKIA[0-9A-Z]{16}|glpat-[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{8,}|eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}|(?:authorization\s*[:=]\s*bearer\s+|bearer\s+)[A-Za-z0-9._~+/=-]{6,}|(?:api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|password|passwd|secret[_-]?key|private[_-]?key|aws_secret_access_key)\s*[:=]\s*["']?[^\s"']{6,}["']?)`)
var secretKVRedactor = regexp.MustCompile(`(?i)((?:authorization\s*[:=]\s*bearer\s+|bearer\s+|(?:api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|password|passwd|secret[_-]?key|private[_-]?key|aws_secret_access_key)\s*[:=]\s*["']?))([^\s"']{6,})`)
var secretTokenRedactor = regexp.MustCompile(`(?:AKIA[0-9A-Z]{16}|glpat-[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{8,}|eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`)

// redactSecrets masks only real credential tokens/values in-place so UUIDs,
// commit SHAs, branch names, and long identifiers remain readable in logs.
func redactSecrets(raw string) string {
	if !boxSecretPattern.MatchString(raw) {
		return raw
	}
	redacted := secretKVRedactor.ReplaceAllString(raw, "${1}***")
	return secretTokenRedactor.ReplaceAllString(redacted, "***")
}

func progressSummary(kind string, event map[string]json.RawMessage) string {
	if kind == "item.started" || kind == "item.completed" {
		var item map[string]json.RawMessage
		if json.Unmarshal(event["item"], &item) != nil {
			return ""
		}
		typ := jsonString(item["type"])
		if typ == "agent_message" && kind == "item.completed" {
			update := strings.TrimSpace(jsonString(item["text"]))
			if !strings.HasPrefix(update, "[progress]") {
				return ""
			}
			update = strings.TrimSpace(strings.TrimPrefix(update, "[progress]"))
			if update == "" || sensitiveProgress.MatchString(update) {
				return "助手已更新说明；详细内容见对话记录 / Assistant update available in chat"
			}
			update = strings.Map(func(r rune) rune {
				if r == '\n' || r == '\t' {
					return r
				}
				if r < ' ' {
					return -1
				}
				return r
			}, update)
			if chars := []rune(update); len(chars) > 2000 {
				update = string(chars[:2000]) + "…"
			}
			return "助手：" + update
		}
		if typ == "command_execution" || typ == "mcp_tool_call" || typ == "file_change" {
			state := jsonString(item["status"])
			if state == "" {
				state = strings.TrimPrefix(kind, "item.")
			}
			name := jsonString(item["tool"])
			if typ == "mcp_tool_call" && name != "" {
				typ += "/" + name
			}
			label := map[string]string{"command_execution": "执行检查 / Check", "mcp_tool_call": "调用工具 / Tool", "file_change": "更新文件 / File update"}[jsonString(item["type"])]
			status := map[string]string{"in_progress": "进行中 / running", "started": "开始 / started", "completed": "完成 / completed", "failed": "失败 / failed"}[state]
			if status == "" {
				status = "状态更新 / updated"
			}
			return label + " · " + status
		}
		return ""
	}
	switch kind {
	case "thread.started", "turn.completed", "turn.failed", "error", "result", "agent_settled":
		return map[string]string{"thread.started": "会话已连接 / Session connected", "turn.completed": "本轮执行完成 / Round completed", "turn.failed": "本轮失败，请查看回执 / Round failed; see receipt", "error": "执行遇到错误，请查看回执 / Error; see receipt", "result": "收到执行结果 / Result received", "agent_settled": "本轮执行完成 / Round completed"}[kind]
	}
	return ""
}

func jsonString(raw json.RawMessage) string { var s string; _ = json.Unmarshal(raw, &s); return s }
