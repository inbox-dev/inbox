package runner

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

const hookOwnerFile = "hook-owner.json"

type hookOwnerRecord struct {
	RoundID        string `json:"round_id"`
	ConversationID string `json:"conversation_id"`
}

func writeHookPassThrough(event string, out io.Writer) error {
	if event == "pre-tool-use" {
		_, err := io.WriteString(out, "{\"decision\":\"allow\"}\n")
		return err
	}
	_, err := io.WriteString(out, "{}\n")
	return err
}

func extractHookConversationID(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var meta struct {
		ConversationID string `json:"conversationId"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.ConversationID)
}

// hookSessionMatches reports whether a hook invocation belongs to the top-level
// Inbox-dispatched session for taskDir rather than a nested child CLI process
// that inherited INBOX_* environment variables.
func hookSessionMatches(taskDir, convID string) bool {
	if convID == "" {
		return true
	}
	roundID := strings.TrimSpace(os.Getenv("INBOX_ROUND_ID"))
	expectedSession := strings.TrimSpace(os.Getenv("INBOX_SESSION_ID"))

	meta, err := workspace.ReadMeta(taskDir)
	if err == nil {
		if roundID != "" && meta.RoundID != "" && meta.RoundID != roundID {
			return false
		}
		if expectedSession == "" {
			expectedSession = strings.TrimSpace(meta.SessionID)
		}
	}
	if expectedSession != "" {
		return convID == expectedSession
	}
	return claimOrMatchHookOwner(taskDir, roundID, convID)
}

func claimOrMatchHookOwner(taskDir, roundID, convID string) bool {
	runDir := filepath.Join(taskDir, ".run")
	if err := os.MkdirAll(runDir, 0755); err != nil {
		return true
	}
	ownerPath := filepath.Join(runDir, hookOwnerFile)
	record := hookOwnerRecord{RoundID: roundID, ConversationID: convID}
	encoded, err := json.Marshal(record)
	if err != nil {
		return true
	}
	if f, err := os.OpenFile(ownerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
		_, _ = f.Write(encoded)
		_ = f.Close()
		return true
	} else if !errors.Is(err, os.ErrExist) {
		return true
	}
	existing, err := readHookOwner(ownerPath)
	if err != nil {
		return true
	}
	if existing.RoundID != roundID && roundID != "" {
		_ = workspace.AtomicWrite(ownerPath, encoded, 0600)
		return true
	}
	return existing.ConversationID == convID
}

func readHookOwner(path string) (hookOwnerRecord, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return hookOwnerRecord{}, err
	}
	var rec hookOwnerRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return hookOwnerRecord{}, err
	}
	return rec, nil
}
