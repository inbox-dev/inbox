//go:build !windows

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStopCommandEscalatesOwnedProcessGroup(t *testing.T) {
	childFile := filepath.Join(t.TempDir(), "child.pid")
	script := `trap '' TERM; sh -c 'trap "" TERM; sleep 30' & child=$!; printf '%s' "$child" > "$CHILD_PID_FILE"; wait`
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "CHILD_PID_FILE="+childFile)
	configureCommand(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(childFile); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(childFile); err != nil {
		_ = cmd.Process.Kill()
		t.Fatal("owned child did not start")
	}
	stopCommand(cmd)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("owned process group survived escalation")
	}
	// The group must no longer contain the spawned child after escalation.
	for time.Now().Before(deadline.Add(4 * time.Second)) {
		if err := syscall.Kill(-cmd.Process.Pid, 0); err == syscall.ESRCH {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	raw, _ := os.ReadFile(childFile)
	t.Fatalf("owned child/group remained after stop (child pid %s)", strings.TrimSpace(string(raw)))
}
