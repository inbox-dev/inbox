//go:build !windows

package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// processIdentity binds a saved PID to its kernel start time and executable.
// ps comm excludes command-line arguments, which may contain private prompts.
func processIdentity(pid int) string {
	if pid <= 0 {
		return ""
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "lstart=", "-o", "comm=").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(string(out))))
	return hex.EncodeToString(sum[:])
}

func processMatches(pid int, identity string) bool {
	if identity == "" || processIdentity(pid) != identity {
		return false
	}
	status, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "stat=").Output()
	return err == nil && !strings.HasPrefix(strings.TrimSpace(string(status)), "Z")
}

func stopOwnedProcess(pid int, identity string) {
	if !processMatches(pid, identity) {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	time.AfterFunc(time.Second, func() {
		if processMatches(pid, identity) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	})
}
