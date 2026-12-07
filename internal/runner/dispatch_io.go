package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type roundIO struct {
	streamPath string
	stream     *os.File
	stderr     *os.File
	read       *os.File
	write      *os.File
}

func openRoundIO(task, runDir string, prevRound int) (*roundIO, error) {
	if prevRound > 0 {
		archive := filepath.Join(runDir, "rounds")
		if err := os.MkdirAll(archive, 0700); err != nil {
			return nil, err
		}
		for _, name := range []string{"stream.jsonl", "stderr.log"} {
			from := filepath.Join(runDir, name)
			to := filepath.Join(archive, strconv.Itoa(prevRound)+"-"+name)
			if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("archive previous %s: %w", name, err)
			}
		}
	}
	resetTailState(task)
	streamPath := filepath.Join(runDir, "stream.jsonl")
	stream, err := os.OpenFile(streamPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	stderr, err := os.OpenFile(filepath.Join(runDir, "stderr.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		_ = stream.Close()
		_ = stderr.Close()
		return nil, err
	}
	return &roundIO{streamPath: streamPath, stream: stream, stderr: stderr, read: read, write: write}, nil
}

func (r *roundIO) closeAll() {
	_ = r.read.Close()
	_ = r.write.Close()
	_ = r.stream.Close()
	_ = r.stderr.Close()
}

func (s *Service) buildTaskEnv(task, id, goal, parent, roundID, sessionID string, namingProject bool, lang string) []string {
	namingVal := "0"
	if namingProject {
		namingVal = "1"
	}
	env := []string{
		"INBOX_WORKSPACE=" + s.paths.Root,
		"INBOX_TASK_DIR=" + task,
		"INBOX_TASK_ID=" + id,
		"INBOX_HANDOFF_PATH=" + filepath.Join(task, ".run", "next-receipt.md"),
		"INBOX_LANGUAGE=" + lang,
		"INBOX_PROJECT_NAMING=" + namingVal,
	}
	if roundID != "" {
		env = append(env, "INBOX_ROUND_ID="+roundID)
	}
	if sessionID != "" {
		env = append(env, "INBOX_SESSION_ID="+sessionID)
	}
	if bin := resolveHookBinary(s.paths.Root); bin != "" {
		env = append(env, "INBOX_BIN="+bin)
	}
	if goal != "" {
		env = append(env, "INBOX_GOAL="+goal)
	}
	if parent != "" {
		env = append(env, "INBOX_PARENT_TASK_ID="+parent)
	}
	return env
}

func (s *Service) resolveProtocol(cfg settings.Config, task, goal, parent string, namingProject, resume bool, caps executor.Capabilities) (bool, string) {
	if caps.WorkspaceHooksProtocol {
		if ready, hookErr := ensureAgyHarnessFiles(s.paths, cfg); hookErr != nil {
			slog.Warn("agy harness protocol sync failed; falling back to inline prompt", "error", hookErr)
		} else if ready {
			return true, ""
		}
		return false, ""
	}
	if caps.InlineDeveloperInstructions {
		if !resume {
			return true, staticInboxProtocol(s.paths, cfg) + "\n" + taskBindingBlock(s.paths.Root, task, goal, parent, namingProject, cfg.Language)
		}
		return true, ""
	}
	return false, ""
}

func startChildProcess(ctx context.Context, binary, project, runDir, selection string, launch executor.Command, rio *roundIO) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, binary, launch.Args...)
	configureCommand(cmd)
	cmd.Dir = project
	if len(launch.Env) > 0 {
		cmd.Env = append(cleanInboxEnv(os.Environ()), launch.Env...)
	}
	var stdinFile *os.File
	if launch.Stdin != "" {
		// Pass a real file descriptor rather than an in-process pipe so a hot
		// reload immediately after launch cannot truncate the child's stdin.
		stdinPath := filepath.Join(runDir, "stdin.txt")
		if err := workspace.AtomicWrite(stdinPath, []byte(launch.Stdin), 0600); err != nil {
			return nil, err
		}
		var err error
		stdinFile, err = os.Open(stdinPath)
		if err != nil {
			return nil, err
		}
		cmd.Stdin = stdinFile
	}
	// The executor always owns a file descriptor to the durable stream so a
	// watcher hot reload or crash never triggers SIGPIPE in a live child.
	cmd.Stdout = rio.stream
	cmd.Stderr = rio.stderr
	// A child inherits only the user environment; credentials remain with its native login.
	if err := cmd.Start(); err != nil {
		if stdinFile != nil {
			_ = stdinFile.Close()
		}
		return nil, fmt.Errorf("start %s: %w", selection, err)
	}
	if stdinFile != nil {
		_ = stdinFile.Close()
	}
	return cmd, nil
}

func (s *Service) watchRoundProcess(parent context.Context, cfg settings.Config, task, id, selection string, cmd *exec.Cmd, cancel, cancelQuota context.CancelFunc, rio *roundIO, state *eventState, job *process) {
	drained := make(chan struct{})
	go func() { defer close(drained); s.drain(task, selection, rio.read, state, 0, cfg); _ = rio.read.Close() }()
	exited := make(chan struct{})
	tailErr := make(chan error, 1)
	go func() { tailErr <- tailStreamFile(rio.streamPath, rio.write, exited, job.detachCh) }()
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	go func() {
		defer close(job.done)
		select {
		case waitErr := <-waitDone:
			close(exited)
			if err := <-tailErr; err != nil {
				waitErr = errors.Join(waitErr, fmt.Errorf("read durable stream: %w", err))
			}
			<-drained
			_ = rio.stream.Close()
			_ = rio.stderr.Close()
			cancelQuota()
			cancel()
			s.finish(parent, cfg, task, selection, state, waitErr, job)
		case <-job.detachCh:
			cancelQuota()
			if err := <-tailErr; err != nil {
				slog.Debug("stream tail ended during detach", "task", id, "error", err)
			}
			<-drained
			_ = rio.stream.Close()
			_ = rio.stderr.Close()
			s.mu.Lock()
			if s.active[id] == job {
				delete(s.active, id)
			}
			s.mu.Unlock()
			slog.Info("process detached for reload", "task", id, "pid", cmd.Process.Pid, "adopted", false)
		}
	}()
}

func cleanInboxEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "INBOX_WORKSPACE", "INBOX_TASK_DIR", "INBOX_TASK_ID", "INBOX_HANDOFF_PATH",
			"INBOX_LANGUAGE", "INBOX_PROJECT_NAMING", "INBOX_GOAL", "INBOX_PARENT_TASK_ID", "INBOX_BIN",
			"INBOX_ROUND_ID", "INBOX_SESSION_ID":
			continue
		}
		out = append(out, kv)
	}
	return out
}
