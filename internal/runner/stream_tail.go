package runner

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

// tailState persists stream and CLI log offsets across watcher hot reloads so
// an adopted executor resumes live progress updates without duplicating lines
// already written by the previous watcher.
type tailState struct {
	RoundID      string `json:"round_id"`
	StreamOffset int64  `json:"stream_offset"`
	AgyCLIOffset int64  `json:"agy_cli_offset,omitempty"`
	StderrOffset int64  `json:"stderr_offset,omitempty"`
}

var tailStateMu sync.Mutex

func tailStatePath(task string) string {
	return filepath.Join(task, ".run", "tail-state.json")
}

func resetTailState(task string) {
	tailStateMu.Lock()
	defer tailStateMu.Unlock()
	_ = os.Remove(tailStatePath(task))
}

func readTailState(task, roundID string) (tailState, bool) {
	tailStateMu.Lock()
	defer tailStateMu.Unlock()
	raw, err := os.ReadFile(tailStatePath(task))
	if err != nil {
		return tailState{}, false
	}
	var st tailState
	if json.Unmarshal(raw, &st) != nil {
		return tailState{}, false
	}
	if roundID != "" && st.RoundID != "" && st.RoundID != roundID {
		return tailState{}, false
	}
	return st, true
}

func updateTailState(task, roundID string, update func(*tailState)) {
	tailStateMu.Lock()
	defer tailStateMu.Unlock()
	path := tailStatePath(task)
	var st tailState
	if raw, err := os.ReadFile(path); err == nil {
		var existing tailState
		if json.Unmarshal(raw, &existing) == nil && (roundID == "" || existing.RoundID == "" || existing.RoundID == roundID) {
			st = existing
		}
	}
	st.RoundID = roundID
	update(&st)
	if data, err := json.Marshal(st); err == nil {
		_ = workspace.AtomicWrite(path, append(data, '\n'), 0600)
	}
}

func fileSizeOrZero(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0
	}
	return info.Size()
}

// tailStreamFile relays the executor-owned stream.jsonl file to the watcher's
// event parser pipe. On normal process exit (exited closed), it drains all
// remaining bytes to EOF before closing destination. On hot-reload detach
// (detach closed), it stops immediately and closes destination so drain()
// flushes its exact consumed offset without waiting for the surviving child.
func tailStreamFile(path string, destination *os.File, exited <-chan struct{}, detach <-chan struct{}) error {
	defer destination.Close()
	source, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer source.Close()
	buf := make([]byte, 64*1024)
	exitObserved := false
	for {
		n, readErr := source.Read(buf)
		for offset := 0; offset < n; {
			written, err := destination.Write(buf[offset:n])
			if err != nil {
				return err
			}
			if written == 0 {
				return io.ErrShortWrite
			}
			offset += written
		}
		if readErr == nil {
			select {
			case <-detach:
				return nil
			default:
			}
			continue
		}
		if readErr != io.EOF {
			return readErr
		}
		if exitObserved {
			return nil // this EOF was read after process exit
		}
		select {
		case <-detach:
			return nil
		case <-exited:
			exitObserved = true
		case <-time.After(25 * time.Millisecond):
		}
	}
}
