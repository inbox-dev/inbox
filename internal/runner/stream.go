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
							if err := writeChatEntry(task, "assistant", message); err != nil {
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

var secretPattern = regexp.MustCompile(`(?i)(?:AKIA[0-9A-Z]{16}|glpat-[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{8,}|eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}|(?:authorization\s*[:=]\s*bearer\s+|bearer\s+)[A-Za-z0-9._~+/=-]{6,}|(?:api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|password|passwd|secret[_-]?key|private[_-]?key|aws_secret_access_key)\s*[:=]\s*["']?[^\s"']{6,}["']?)`)
var secretKVRedactor = regexp.MustCompile(`(?i)((?:authorization\s*[:=]\s*bearer\s+|bearer\s+|(?:api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|password|passwd|secret[_-]?key|private[_-]?key|aws_secret_access_key)\s*[:=]\s*["']?))([^\s"']{6,})`)
var secretTokenRedactor = regexp.MustCompile(`(?:AKIA[0-9A-Z]{16}|glpat-[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{8,}|eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`)

// redactSecrets masks only real credential tokens/values in-place so UUIDs,
// commit SHAs, branch names, and long identifiers remain readable in logs.
func redactSecrets(raw string) string {
	if !secretPattern.MatchString(raw) {
		return raw
	}
	redacted := secretKVRedactor.ReplaceAllString(raw, "${1}***")
	return secretTokenRedactor.ReplaceAllString(redacted, "***")
}

func jsonString(raw json.RawMessage) string { var s string; _ = json.Unmarshal(raw, &s); return s }
