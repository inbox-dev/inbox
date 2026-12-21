//go:build darwin

package runner

import (
	"os/exec"
	"testing"
)

func TestSleepGuardLifecycle(t *testing.T) {
	orig := newSleepGuardCmd
	t.Cleanup(func() { newSleepGuardCmd = orig })

	starts := 0
	newSleepGuardCmd = func(int) *exec.Cmd {
		starts++
		return exec.Command("sleep", "10")
	}

	var guard sleepGuard
	t.Cleanup(func() { guard.sync(0) })

	guard.sync(0)
	if starts != 0 || guard.cmd != nil {
		t.Fatalf("expected no guard at 0 active, starts=%d cmd=%v", starts, guard.cmd)
	}

	guard.sync(1)
	if starts != 1 || guard.cmd == nil {
		t.Fatalf("expected guard started at 1 active, starts=%d cmd=%v", starts, guard.cmd)
	}
	firstPID := guard.cmd.Process.Pid

	guard.sync(2)
	if starts != 1 || guard.cmd.Process.Pid != firstPID {
		t.Fatalf("expected existing guard reused at 2 active, starts=%d", starts)
	}

	guard.sync(0)
	if guard.cmd != nil {
		t.Fatalf("expected guard released at 0 active")
	}
}
