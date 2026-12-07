package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type progressState = executor.ProgressState

func newProgressState() *progressState {
	return executor.NewProgressState(redactSecrets)
}

func compactOneLine(raw string) string {
	return newProgressState().CompactOneLine(raw)
}

func formatLabeledBlock(label, text string) string {
	return newProgressState().FormatLabeledBlock(label, text)
}

func engineCaps(engine string) executor.Capabilities {
	adapter, _ := executors.Get(engine)
	return executor.CapabilitiesOf(adapter)
}

// extractProgressEvents converts one raw JSON stream line into faithful,
// verbatim progress log entries and assistant chat messages without adding
// editorial commentary.
func extractProgressEvents(engine string, rawLine []byte, turn executor.TurnState, state *progressState) ([]string, []string) {
	if state == nil {
		state = newProgressState()
	}
	var event map[string]json.RawMessage
	if json.Unmarshal(rawLine, &event) != nil {
		return nil, nil
	}
	var entries, chat []string
	addAssistant := func(raw string, checkSuffix bool) {
		msg := state.SanitizeText(raw)
		if msg == "" || msg == state.LastText {
			return
		}
		for _, prev := range state.Emitted {
			if prev == msg || (checkSuffix && strings.HasSuffix(msg, prev)) {
				return
			}
		}
		entries = append(entries, state.FormatLabeledBlock("assistant", msg))
		chat = append(chat, msg)
		state.Emitted = append(state.Emitted, msg)
		state.LastText = msg
	}
	if adapter, ok := executors.Get(engine); ok {
		if parser, ok := adapter.(executor.ProgressParser); ok {
			for _, ev := range parser.ParseProgressLine(event, turn, state) {
				if ev.AssistantText != "" {
					addAssistant(ev.AssistantText, ev.CheckSuffix)
				}
				if ev.Entry != "" {
					entries = append(entries, ev.Entry)
				}
			}
			return entries, chat
		}
	}
	for _, line := range turn.ProgressLines {
		if cleaned := state.SanitizeText(line); cleaned != "" {
			entries = append(entries, cleaned)
		}
	}
	return entries, chat
}

// writeProgressLog prepends entries atomically so the newest events are always
// at the top of .run/progress.log. Multi-line entries retain verbatim formatting
// on subsequent lines without altering Markdown or code blocks.
func writeProgressLog(task string, entries []string) error {
	if len(entries) == 0 {
		return nil
	}
	path := filepath.Join(task, ".run", "progress.log")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var prefix strings.Builder
	stamp := time.Now().Format("15:04:05")
	for i := len(entries) - 1; i >= 0; i-- {
		entry := strings.TrimSpace(entries[i])
		if entry == "" {
			continue
		}
		first, rest, multiline := strings.Cut(entry, "\n")
		fmt.Fprintf(&prefix, "%s %s\n", stamp, first)
		if multiline {
			prefix.WriteString(rest)
			if !strings.HasSuffix(rest, "\n") {
				prefix.WriteByte('\n')
			}
		}
	}
	if prefix.Len() == 0 {
		return nil
	}
	return workspace.AtomicWrite(path, append([]byte(prefix.String()), old...), 0600)
}
