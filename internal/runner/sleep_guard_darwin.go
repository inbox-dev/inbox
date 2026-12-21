//go:build darwin

package runner

import (
	"log/slog"
	"os"
	"os/exec"
	"strconv"
)

var newSleepGuardCmd = func(pid int) *exec.Cmd {
	return exec.Command("caffeinate", "-i", "-w", strconv.Itoa(pid))
}

type sleepGuard struct {
	cmd *exec.Cmd
}

func (g *sleepGuard) sync(activeCount int) {
	if activeCount > 0 {
		if g.cmd != nil {
			return
		}
		cmd := newSleepGuardCmd(os.Getpid())
		if err := cmd.Start(); err != nil {
			slog.Debug("sleep guard start skipped", "error", err)
			return
		}
		g.cmd = cmd
		slog.Debug("sleep guard acquired", "pid", cmd.Process.Pid, "active", activeCount)
		return
	}
	if g.cmd == nil {
		return
	}
	cmd := g.cmd
	g.cmd = nil
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
	slog.Debug("sleep guard released")
}
