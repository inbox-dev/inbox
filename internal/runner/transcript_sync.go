package runner

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

// nativeTranscriptPath locates the harness's durable transcript file for a
// session so receipt.md can link to it and Inbox can capture out-of-band turns.
func nativeTranscriptPath(engine, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	switch engine {
	case "agy":
		base := os.Getenv("AGY_HOME")
		if base == "" {
			base = filepath.Join(home, ".gemini", "antigravity-cli")
		}
		p := filepath.Join(base, "brain", sessionID, ".system_generated", "logs", "transcript.jsonl")
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	case "codex":
		base := os.Getenv("CODEX_HOME")
		if base == "" {
			base = filepath.Join(home, ".codex")
		}
		var found string
		_ = filepath.WalkDir(filepath.Join(base, "sessions"), func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || found != "" {
				return nil
			}
			if !d.IsDir() && strings.HasSuffix(d.Name(), sessionID+".jsonl") {
				found = path
				return filepath.SkipAll
			}
			return nil
		})
		return found
	}
	return ""
}

// syncExternalHarnessTurns inspects the native agy transcript before resuming a
// session and appends any direct terminal/app turns (done outside Inbox) to
// chat.md so Inbox does not miss harness-only user/assistant exchanges.
func syncExternalHarnessTurns(task string, meta workspace.Meta) {
	if meta.Engine != "agy" || meta.SessionID == "" {
		return
	}
	trPath := nativeTranscriptPath(meta.Engine, meta.SessionID)
	if trPath == "" {
		return
	}
	cursorPath := filepath.Join(task, ".run", "transcript-sync.json")
	var cursor struct {
		SessionID string `json:"session_id"`
		LastStep  int    `json:"last_step"`
	}
	if raw, err := os.ReadFile(cursorPath); err == nil {
		_ = json.Unmarshal(raw, &cursor)
	}
	if cursor.SessionID != meta.SessionID {
		cursor.SessionID = meta.SessionID
		cursor.LastStep = -1
	}

	f, err := os.Open(trPath)
	if err != nil {
		return
	}
	defer f.Close()

	chatBytes, _ := os.ReadFile(filepath.Join(task, ".run", "chat.md"))
	chatText := string(chatBytes)

	maxStep := cursor.LastStep
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scan.Scan() {
		var step struct {
			StepIndex int    `json:"step_index"`
			Type      string `json:"type"`
			Content   string `json:"content"`
			Response  string `json:"response"`
		}
		if json.Unmarshal(scan.Bytes(), &step) != nil {
			continue
		}
		if step.StepIndex <= cursor.LastStep {
			continue
		}
		if step.StepIndex > maxStep {
			maxStep = step.StepIndex
		}
		// Only backfill after we already had a previous cursor, so we don't
		// duplicate historical Inbox-dispatched turns on first initialization.
		if cursor.LastStep < 0 {
			continue
		}
		switch step.Type {
		case "USER_INPUT":
			body := extractAgyUserRequest(step.Content)
			if body != "" && !strings.Contains(chatText, body) {
				_ = appendChat(task, "harness-user", redactSecrets(body))
				chatText += "\n" + body
			}
		case "PLANNER_RESPONSE":
			resp := strings.TrimSpace(step.Response)
			if resp != "" && !strings.Contains(chatText, resp) {
				_ = appendChat(task, "harness-assistant", redactSecrets(resp))
				chatText += "\n" + resp
			}
		}
	}
	if maxStep > cursor.LastStep {
		cursor.LastStep = maxStep
		if data, err := json.Marshal(cursor); err == nil {
			_ = workspace.AtomicWrite(cursorPath, append(data, '\n'), 0600)
		}
	}
}

func extractAgyUserRequest(raw string) string {
	const startTag = "<USER_REQUEST>"
	const endTag = "</USER_REQUEST>"
	s := strings.Index(raw, startTag)
	if s < 0 {
		return strings.TrimSpace(raw)
	}
	rest := raw[s+len(startTag):]
	if e := strings.Index(rest, endTag); e >= 0 {
		rest = rest[:e]
	}
	return strings.TrimSpace(rest)
}
