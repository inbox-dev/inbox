package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var classifierRetryDelay = 2 * time.Second

const classifierMaxAttempts = 2

func ensureClassifierDir(stateDir string) string {
	dir := filepath.Join(stateDir, "classifier-cwd")
	if err := os.MkdirAll(dir, 0700); err == nil {
		return dir
	}
	return os.TempDir()
}

func runClassifierPrompt(parent context.Context, paths workspace.Paths, cfg settings.Config, prompt string) ([]byte, error) {
	engine, ok := cfg.Engines[cfg.DefaultExecutor]
	if !ok {
		return nil, fmt.Errorf("default executor %q is not configured", cfg.DefaultExecutor)
	}
	command := engine.Command
	if command == "" {
		command = cfg.DefaultExecutor
	}
	binary, err := exec.LookPath(command)
	if err != nil {
		return nil, fmt.Errorf("classification command: %w", err)
	}
	adapter, ok := executors.Get(cfg.DefaultExecutor)
	if !ok {
		return nil, fmt.Errorf("classification executor %q is not supported", cfg.DefaultExecutor)
	}
	classifier, ok := adapter.(executor.Classifier)
	if !ok {
		return nil, fmt.Errorf("classification executor %q is not supported", cfg.DefaultExecutor)
	}
	retryable, _ := adapter.(executor.RetryClassifier)
	workDir := ensureClassifierDir(paths.State())
	var lastErr error
	for attempt := 1; attempt <= classifierMaxAttempts; attempt++ {
		out, callErr := execClassifierOnce(parent, binary, workDir, paths.State(), classifier, cfg.ResolveClassifierConfig(), prompt)
		if callErr == nil {
			return out, nil
		}
		lastErr = callErr
		if attempt >= classifierMaxAttempts || parent.Err() != nil || retryable == nil || !retryable.IsTransient(callErr) {
			return nil, lastErr
		}
		if err := sleepContext(parent, classifierRetryDelay); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func execClassifierOnce(parent context.Context, binary, workDir, stateDir string, classifier executor.Classifier, cfg executor.Config, prompt string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, classifierCallTimeout)
	defer cancel()
	spec, err := classifier.BuildClassificationCommand(cfg, prompt, stateDir)
	if err != nil {
		return nil, err
	}
	if spec.OutputPath != "" {
		defer func() { _ = os.Remove(spec.OutputPath) }()
	}
	cmd := exec.CommandContext(ctx, binary, spec.Args...)
	configureCommand(cmd)
	cmd.Cancel = func() error { stopCommand(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = workDir
	cmd.Env = cleanInboxEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if spec.Stdin != "" {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return nil, fmt.Errorf("classification call: %w (%s)", err, truncateEnds(detail, 200, 0))
		}
		return nil, fmt.Errorf("classification call: %w", err)
	}
	if spec.OutputPath != "" {
		output, err = os.ReadFile(spec.OutputPath)
		if err != nil {
			return nil, err
		}
	}
	if spec.UnwrapOutput != nil {
		output = spec.UnwrapOutput(output)
	}
	return output, nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
