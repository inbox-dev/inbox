package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// QueueReply persists user intent independently of a receipt being replaced.
// The content key deduplicates the same draft while it is still pending.
func QueueReply(task, text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("reply is empty")
	}
	if len(text) > 8<<20 {
		return fmt.Errorf("reply exceeds 8 MiB")
	}
	if _, err := os.Stat(filepath.Join(task, "receipt.md")); err != nil {
		return err
	}
	dir := filepath.Join(task, ".run", "reply-inbox")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(text))
	name := hex.EncodeToString(sum[:]) + ".md"
	path := filepath.Join(dir, name)
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return AtomicWrite(path, []byte(text), 0600)
}
