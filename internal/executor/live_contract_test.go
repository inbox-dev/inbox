//go:build live

package executor_test

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/executor/agy"
	"github.com/inbox-dev/inbox/internal/executor/codex"
)

// Run manually when changing executor stream/quota parsers:
//
//	go test -v -tags=live ./internal/executor/...
func TestLiveAgyQuotaContract(t *testing.T) {
	bin, err := exec.LookPath("agy")
	if err != nil {
		t.Skip("agy binary not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, agy.UsageCommand()...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("agy %v failed: %v\nstderr=%s", agy.UsageCommand(), err, strings.TrimSpace(stderr.String()))
	}
	quota, err := agy.ParseQuota(stdout.Bytes())
	if err != nil {
		t.Fatalf("agy.ParseQuota rejected live CLI output: %v\nraw=%s", err, stdout.String())
	}
	if len(quota) == 0 {
		t.Fatal("agy.ParseQuota returned empty payload")
	}
	t.Logf("agy live quota contract OK (%d bytes)", len(quota))
}

func TestLiveAgyStreamContract(t *testing.T) {
	bin, err := exec.LookPath("agy")
	if err != nil {
		t.Skip("agy binary not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	e := agy.Executor{}
	cmdSpec, err := e.BuildCommand(ctx, executor.Config{Command: bin, Effort: "low"}, executor.RunSpec{
		WorkspaceRoot: t.TempDir(),
		Prompt:        "Reply with only the word OK. Do not call any tools.",
	})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, cmdSpec.Args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("agy stream command failed: %v\nstderr=%s", err, strings.TrimSpace(stderr.String()))
	}
	var state executor.TurnState
	scan := bufio.NewScanner(&stdout)
	scan.Buffer(make([]byte, 4096), 4*1024*1024)
	for scan.Scan() {
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 {
			continue
		}
		_ = e.ParseStreamLine(line, &state)
	}
	if state.SessionID == "" || !state.Completed || len(state.Usage) == 0 {
		t.Fatalf("agy stream contract mismatch: session=%q completed=%v usage=%s ctx=%d", state.SessionID, state.Completed, state.Usage, state.ContextTokens)
	}
	t.Logf("agy live stream contract OK: session=%s ctx=%d steps=%d", state.SessionID, state.ContextTokens, state.Steps)
}

func TestLiveCodexStreamContract(t *testing.T) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex binary not installed")
	}
	if strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) == "" {
		authCtx, authCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer authCancel()
		if err := exec.CommandContext(authCtx, bin, "login", "status").Run(); err != nil {
			t.Skip("codex is not authenticated (run `codex login` or set OPENAI_API_KEY)")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tmp := t.TempDir()
	e := codex.Executor{}
	cmdSpec, err := e.BuildCommand(ctx, executor.Config{Command: bin}, executor.RunSpec{
		WorkspaceRoot: tmp,
		RunDir:        tmp,
		SandboxMode:   "read-only",
		Unattended:    true,
		ExtraOptions:  []string{"--ephemeral"},
		Prompt:        "Reply with only the word OK. Do not run commands.",
	})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, cmdSpec.Args...)
	cmd.Dir = tmp
	cmd.Stdin = strings.NewReader(cmdSpec.Stdin)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("codex exec failed: %v\nstdout=%s\nstderr=%s", err, strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()))
	}
	var state executor.TurnState
	scan := bufio.NewScanner(&stdout)
	scan.Buffer(make([]byte, 4096), 4*1024*1024)
	for scan.Scan() {
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 {
			continue
		}
		_ = e.ParseStreamLine(line, &state)
	}
	if state.SessionID == "" || !state.Completed || len(state.Usage) == 0 {
		t.Fatalf("codex stream contract mismatch: session=%q completed=%v usage=%s", state.SessionID, state.Completed, state.Usage)
	}
	t.Logf("codex live stream contract OK: session=%s ctx=%d", state.SessionID, state.ContextTokens)
}
